package stationops

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"golang.org/x/sync/errgroup"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
)

// Dispatcher reads immutable commands from the management journal. It uses a
// separate, admission-constrained member client to submit an intent on the
// current member Node, then the S1U services execute that intent locally.
//
// Robots are delivered to a few at a time, so that a member that does not
// answer does not hold the others' commands past the delivery window.
type Dispatcher struct {
	Commands coreclient.ConfigMapInterface
	Results  ExecutionJournal
	Targets  TargetResolver
	Writers  MemberClients
}

const commandSelector = "station.rlark.io/robot-operation=true"
const deliveryConcurrency = 16

// retention is how long commands and their results are kept.
const retention = 24 * time.Hour

func (d Dispatcher) Once(ctx context.Context) error {
	options := metav1.ListOptions{Limit: 250, LabelSelector: commandSelector}
	var group errgroup.Group
	group.SetLimit(deliveryConcurrency)
	defer func() { _ = group.Wait() }()
	for {
		list, err := d.Commands.List(ctx, options)
		if err != nil {
			return err
		}
		for i := range list.Items {
			record := &list.Items[i]
			created := record.CreationTimestamp.Time
			issued, err := time.Parse(time.RFC3339Nano, record.Data[issuedDataKey])
			if err != nil || issued.Sub(created) > 5*time.Second || created.Sub(issued) > 5*time.Second {
				continue
			}
			if record.DeletionTimestamp != nil || record.Immutable == nil || !*record.Immutable ||
				created.IsZero() || time.Since(created) > deliveryWindow {
				continue
			}
			var command Command
			if err := json.Unmarshal([]byte(record.Data[commandDataKey]), &command); err != nil ||
				record.Name != commandName(command.Request) || !command.Request.valid() || command.Actor == "" || command.Kind == "pose-hold" {
				continue
			}
			group.Go(func() error {
				step, cancel := context.WithTimeout(ctx, 8*time.Second)
				defer cancel()
				if err := d.deliver(step, command, issued); err != nil && !errors.Is(err, ErrTarget) {
					slog.Warn("station intent delivery deferred", "request_id", command.ID,
						"cluster_id", command.ClusterID, "node", command.Name, "error", err)
				}
				return nil
			})
		}
		if list.GetContinue() == "" {
			return nil
		}
		options.Continue = list.GetContinue()
	}
}

// Sweep deletes commands older than the retention with their results. A result goes first: a command left without one
// is long past the delivery window and is not sent again.
func (d Dispatcher) Sweep(ctx context.Context) error {
	options := metav1.ListOptions{Limit: 250, LabelSelector: commandSelector}
	for {
		list, err := d.Commands.List(ctx, options)
		if err != nil {
			return err
		}
		for _, record := range list.Items {
			if time.Since(record.CreationTimestamp.Time) <= retention {
				continue
			}
			if err := d.Results.Forget(ctx, record.Name); err != nil {
				return err
			}
			if err := d.Commands.Delete(ctx, record.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
		}
		if list.GetContinue() == "" {
			return nil
		}
		options.Continue = list.GetContinue()
	}
}

func (d Dispatcher) deliver(ctx context.Context, command Command, created time.Time) error {
	state, err := d.Results.Lookup(ctx, command.Request)
	if err != nil || state != ExecutionPending {
		return err
	}
	if _, err := d.Targets.Resolve(ctx, command.Target); err != nil {
		return err
	}
	member, err := d.Writers.MemberClient(ctx, command.ClusterID)
	if err != nil {
		return err
	}
	executor := Executor{
		ClusterID: command.ClusterID, NodeName: command.Name, Journal: d.Results,
		Robot: MemberRobot{Nodes: member.CoreV1().Nodes(), Name: command.Name, IssuedAt: created},
	}
	_, err = executor.Execute(ctx, command)
	return err
}

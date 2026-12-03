package stationops

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
)

// Dispatcher reads immutable commands from the management journal. It uses a
// separate, admission-constrained member client to submit an intent on the
// current member Node, then the S1U services execute that intent locally.
type Dispatcher struct {
	Commands coreclient.ConfigMapInterface
	Results  ExecutionJournal
	Targets  TargetResolver
	Writers  MemberClients
}

func (d Dispatcher) Once(ctx context.Context) error {
	if d.Commands == nil || d.Results == nil || d.Targets == nil || d.Writers == nil {
		return errors.New("station dispatcher clients unavailable")
	}
	options := metav1.ListOptions{Limit: 250, LabelSelector: "station.rlark.io/robot-operation=true"}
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
				created.IsZero() || time.Since(created) > 45*time.Second {
				continue
			}
			var command Command
			if err := json.Unmarshal([]byte(record.Data[commandDataKey]), &command); err != nil ||
				record.Name != commandName(command.Request) || !command.Request.valid() || command.Actor == "" || command.Kind == "pose-hold" {
				continue
			}
			step, cancel := context.WithTimeout(ctx, 8*time.Second)
			err = d.deliver(step, command, issued)
			cancel()
			if err != nil && !errors.Is(err, ErrTarget) {
				slog.Warn("station intent delivery deferred", "request_id", command.ID,
					"cluster_id", command.ClusterID, "node", command.Name)
			}
		}
		if list.GetContinue() == "" {
			return nil
		}
		if options.Continue == list.GetContinue() {
			return errors.New("station dispatcher cursor did not advance")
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
	if member == nil {
		return errors.New("station writer client unavailable")
	}
	executor := Executor{
		ClusterID: command.ClusterID, NodeName: command.Name, Journal: d.Results,
		Robot: MemberRobot{Nodes: member.CoreV1().Nodes(), Name: command.Name, IssuedAt: created},
	}
	_, err = executor.Execute(ctx, command)
	return err
}

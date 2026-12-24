package stationops

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/tools/pager"
)

// Dispatcher reads immutable commands from the management journal. It uses a
// separate, admission-constrained member client to submit an intent on the
// current member Node, then the S1U services execute that intent locally.
//
// Robots are delivered to a few at a time, so that a member that does not
// answer does not hold the others' commands past the delivery window.
type Dispatcher struct {
	Commands coreclient.ConfigMapInterface
	Results  KubernetesExecutionJournal
	Targets  TargetResolver
	Writers  MemberClients
}

const commandSelector = commandLabel + "=true"
const deliveryConcurrency = 16

// retention is how long commands and their results are kept.
const retention = 24 * time.Hour

func (d Dispatcher) Once(ctx context.Context) error {
	return deliverEach(ctx, d.Commands, commandSelector, 8*time.Second, func(record *corev1.ConfigMap) func(context.Context) {
		command, issued, ok := deliverable(record)
		if !ok {
			return nil
		}
		return func(ctx context.Context) {
			if err := d.deliver(ctx, command, issued); err != nil && !errors.Is(err, ErrTarget) {
				slog.Warn("station intent delivery deferred", "request_id", command.ID,
					"cluster_id", command.ClusterID, "node", command.Name, "error", err)
			}
		}
	})
}

// deliverEach delivers what the selected records ask for, each within its own time. delivery is nil for a record with
// nothing to deliver.
func deliverEach(ctx context.Context, records coreclient.ConfigMapInterface, selector string, within time.Duration,
	delivery func(*corev1.ConfigMap) func(context.Context)) error {
	var group errgroup.Group
	group.SetLimit(deliveryConcurrency)
	defer func() { _ = group.Wait() }()
	return eachRecord(ctx, records, selector, func(record *corev1.ConfigMap) error {
		if deliver := delivery(record); deliver != nil {
			group.Go(func() error {
				ctx, cancel := context.WithTimeout(ctx, within)
				defer cancel()
				deliver(ctx)
				return nil
			})
		}
		return nil
	})
}

// Sweep deletes commands older than the retention with their results. A result goes first: a command left without one
// is long past the delivery window and is not sent again.
func (d Dispatcher) Sweep(ctx context.Context) error {
	return eachRecord(ctx, d.Commands, commandSelector, func(record *corev1.ConfigMap) error {
		if time.Since(record.CreationTimestamp.Time) <= retention {
			return nil
		}
		if err := d.Results.Forget(ctx, record.Name); err != nil {
			return err
		}
		if err := d.Commands.Delete(ctx, record.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
		return nil
	})
}

// eachRecord visits the ConfigMaps a selector names, page by page, until visit fails.
func eachRecord(ctx context.Context, records coreclient.ConfigMapInterface, selector string, visit func(*corev1.ConfigMap) error) error {
	pages := pager.New(func(ctx context.Context, options metav1.ListOptions) (runtime.Object, error) {
		return records.List(ctx, options)
	})
	return pages.EachListItem(ctx, metav1.ListOptions{LabelSelector: selector}, func(record runtime.Object) error {
		return visit(record.(*corev1.ConfigMap))
	})
}

// deliverable reads a command record, and says whether the command may still be sent. The gateway wrote it under another
// identity, which may not reach a robot: what the dispatcher acts on is checked here. Holds have a delivery of their own.
func deliverable(record *corev1.ConfigMap) (command Command, issued time.Time, ok bool) {
	created := record.CreationTimestamp.Time
	if record.DeletionTimestamp != nil || time.Since(created) > deliveryWindow {
		return command, issued, false
	}
	command, issued, ok = readCommand(record)
	complete := command.Actor != "" && command.Request.valid() && record.Name == commandName(command.Request)
	timely := issued.Sub(created).Abs() <= clockTolerance
	return command, issued, ok && complete && timely && command.Kind != kindHold
}

func (d Dispatcher) deliver(ctx context.Context, command Command, issued time.Time) error {
	state, err := d.Results.Lookup(ctx, command.Request)
	if err != nil || state != ExecutionPending {
		return err
	}
	robot, err := d.robot(ctx, command.Target, issued)
	if err != nil {
		return err
	}
	return execute(ctx, d.Results, robot, command)
}

// robot opens the target's Node for an intent issued at that time, once the target is verified.
func (d Dispatcher) robot(ctx context.Context, target Target, issued time.Time) (MemberRobot, error) {
	if _, err := d.Targets.Resolve(ctx, target); err != nil {
		return MemberRobot{}, err
	}
	member, err := d.Writers.MemberClient(ctx, target.ClusterID)
	if err != nil {
		return MemberRobot{}, err
	}
	return MemberRobot{Nodes: member.CoreV1().Nodes(), Name: target.Name, IssuedAt: issued}, nil
}

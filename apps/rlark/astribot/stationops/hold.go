package stationops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/retry"
)

const holdTTL = 3 * time.Second
const holdLabel = "station.rlark.io/robot-hold"
const holdSelector = holdLabel + "=true"

// holdAction is what an operator does with a hold: the pose route's actions but stop.
type holdAction string

const (
	holdBegin   holdAction = "hold-begin"
	holdRenew   holdAction = "hold-renew"
	holdRelease holdAction = "hold-release"
)

type Hold struct {
	Request
	Actor    string
	Until    int64
	Revision int64
	Armed    bool
	Released bool
}

type Holds struct {
	Records coreclient.ConfigMapInterface
}

// holdName is the name of the one hold record of a robot.
func holdName(target Target) string {
	return commandName(Request{Target: target}) + "-hold"
}

func (h Holds) Update(ctx context.Context, request Request, actor string, action holdAction, now time.Time) error {
	name := holdName(request.Target)
	return retry.OnError(retry.DefaultBackoff, writtenMeanwhile, func() error {
		var current Hold
		record, err := h.Records.Get(ctx, name, metav1.GetOptions{})
		if err == nil {
			current, err = readHold(record)
		}
		first := apierrors.IsNotFound(err)
		if err != nil && !first {
			return err
		}
		next, err := current.after(request, actor, action, now)
		if err != nil || next == current {
			return err
		}
		payload, _ := json.Marshal(next)
		data := map[string]string{"hold": string(payload)}
		if first {
			labelled := metav1.ObjectMeta{Name: name, Labels: map[string]string{holdLabel: "true"}}
			_, err = h.Records.Create(ctx, &corev1.ConfigMap{ObjectMeta: labelled, Data: data}, metav1.CreateOptions{})
			return err
		}
		record.Data = data
		_, err = h.Records.Update(ctx, record, metav1.UpdateOptions{})
		return err
	})
}

// readHold is the hold a record holds: ErrConflict when the record is not one Update made.
func readHold(record *corev1.ConfigMap) (hold Hold, err error) {
	err = json.Unmarshal([]byte(record.Data["hold"]), &hold)
	complete := hold.Actor != "" && hold.Request.valid() && record.Name == holdName(hold.Target)
	if err != nil || !complete {
		return Hold{}, ErrConflict
	}
	return hold, nil
}

// after is the robot's hold once the action is taken: the current one when there is nothing to change. The current
// hold is empty when the robot never had one.
func (h Hold) after(request Request, actor string, action holdAction, now time.Time) (Hold, error) {
	next := Hold{
		Request: request, Actor: actor, Until: now.Add(holdTTL).UnixMilli(),
		Revision: max(now.UnixMilli(), h.Revision+1),
	}
	same := h.Request == request && h.Actor == actor
	live := h.Until > now.UnixMilli()
	switch action {
	case holdBegin:
		if same {
			return h, ErrConflict
		}
		if live {
			return h, errHoldLive
		}
	case holdRenew:
		if !same || !live {
			return h, errHoldEnded
		}
		if h.Armed && h.Until >= next.Until {
			return h, nil
		}
		next.Armed = true
	case holdRelease:
		if h != (Hold{}) && !same {
			return h, nil
		}
		next.Until, next.Released = 0, true
	}
	return next, nil
}

// deliverable says whether the robot may still be told of the hold: of its deadline while it is live, of its release
// shortly after.
func (h Hold) deliverable(now time.Time) bool {
	if h.Released {
		return h.Revision >= now.Add(-holdTTL).UnixMilli() && h.Revision <= now.Add(time.Second).UnixMilli()
	}
	return h.Armed && h.Until > now.UnixMilli() && h.Until <= now.Add(holdTTL).UnixMilli()
}

func (d Dispatcher) DeliverHolds(ctx context.Context, records coreclient.ConfigMapInterface) error {
	var group errgroup.Group
	group.SetLimit(deliveryConcurrency)
	defer func() { _ = group.Wait() }()
	return eachRecord(ctx, records, holdSelector, func(record *corev1.ConfigMap) error {
		hold, err := readHold(record)
		if err != nil || !hold.deliverable(time.Now()) {
			return nil
		}
		group.Go(func() error {
			step, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
			defer cancel()
			err := d.deliverHold(step, hold)
			if err != nil && !errors.Is(err, ErrTarget) && !errors.Is(err, ErrConflict) && !apierrors.IsConflict(err) {
				slog.Warn("station hold delivery deferred", "cluster_id", hold.ClusterID, "node", hold.Name, "error", err)
			}
			return nil
		})
		return nil
	})
}

func (d Dispatcher) deliverHold(ctx context.Context, hold Hold) error {
	robot, err := d.robot(ctx, hold.Target, time.Now())
	if err != nil {
		return err
	}
	// The device checks the deadline itself. Delayed delivery cannot renew it.
	value := fmt.Sprintf("%s.%d.%d", hold.ID, hold.Revision, hold.Until)
	return robot.write(ctx, hold.NodeUID, intent{"hold", value})
}

package stationops

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/retry"
)

const holdTTL = 3 * time.Second
const holdSelector = "station.rlark.io/robot-hold=true"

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

func (h Holds) Update(ctx context.Context, request Request, actor, action string, now time.Time) error {
	if h.Records == nil {
		return errors.New("station hold store unavailable")
	}
	name := commandName(Request{Target: request.Target}) + "-hold"
	return retry.OnError(retry.DefaultBackoff, func(err error) bool {
		return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
	}, func() error {
		record, err := h.Records.Get(ctx, name, metav1.GetOptions{})
		create := apierrors.IsNotFound(err)
		if err != nil && !create {
			return err
		}
		var current Hold
		if create {
			record = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Name: name, Labels: map[string]string{"station.rlark.io/robot-hold": "true"},
			}}
		} else if json.Unmarshal([]byte(record.Data["hold"]), &current) != nil || current.Target != request.Target {
			return ErrConflict
		}
		next := Hold{Request: request, Actor: actor, Until: now.Add(holdTTL).UnixMilli(), Revision: now.UnixMilli()}
		same := !create && current.Request == request && current.Actor == actor
		live := current.Until > now.UnixMilli()
		switch action {
		case "hold-begin":
			if same || live {
				return ErrConflict
			}
		case "hold-renew":
			next.Armed = true
			if !same || !live {
				return ErrConflict
			}
			if current.Armed && current.Until >= next.Until {
				return nil
			}
		case "hold-release":
			if !create && !same {
				return nil
			}
			next.Until = 0
			next.Released = true
		default:
			return ErrConflict
		}
		if next.Revision <= current.Revision {
			next.Revision = current.Revision + 1
		}
		payload, err := json.Marshal(next)
		if err != nil {
			return err
		}
		record.Data = map[string]string{"hold": string(payload)}
		if create {
			_, err = h.Records.Create(ctx, record, metav1.CreateOptions{})
		} else {
			_, err = h.Records.Update(ctx, record, metav1.UpdateOptions{})
		}
		return err
	})
}

func (d Dispatcher) DeliverHolds(ctx context.Context, records coreclient.ConfigMapInterface) error {
	if records == nil {
		return errors.New("station hold reader unavailable")
	}
	options := metav1.ListOptions{LabelSelector: holdSelector, Limit: 100}
	for {
		items, err := records.List(ctx, options)
		if err != nil {
			return err
		}
		for _, record := range items.Items {
			var hold Hold
			if json.Unmarshal([]byte(record.Data["hold"]), &hold) != nil || !hold.Request.valid() || hold.Actor == "" ||
				record.Name != commandName(Request{Target: hold.Target})+"-hold" {
				continue
			}
			now := time.Now()
			if hold.Released {
				if hold.Revision < now.Add(-holdTTL).UnixMilli() || hold.Revision > now.Add(time.Second).UnixMilli() {
					continue
				}
			} else if !hold.Armed || hold.Until <= now.UnixMilli() || hold.Until > now.Add(holdTTL).UnixMilli() {
				continue
			}
			step, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
			err := d.deliverHold(step, hold)
			cancel()
			if err != nil && !errors.Is(err, ErrTarget) && !errors.Is(err, ErrConflict) && !apierrors.IsConflict(err) {
				slog.Warn("station hold delivery deferred", "cluster_id", hold.ClusterID, "node", hold.Name, "error", err)
			}
		}
		if items.Continue == "" {
			return nil
		}
		options.Continue = items.Continue
	}
}

func (d Dispatcher) deliverHold(ctx context.Context, hold Hold) error {
	if _, err := d.Targets.Resolve(ctx, hold.Target); err != nil {
		return err
	}
	member, err := d.Writers.MemberClient(ctx, hold.ClusterID)
	if err != nil {
		return err
	}
	if member == nil {
		return errors.New("station member writer unavailable")
	}
	robot := MemberRobot{Nodes: member.CoreV1().Nodes(), Name: hold.Name, IssuedAt: time.Now()}
	// The device checks the deadline itself. Delayed delivery cannot renew it.
	return robot.write(ctx, hold.NodeUID, "hold", hold.ID+"."+strconv.FormatInt(hold.Revision, 10)+"."+strconv.FormatInt(hold.Until, 10), stationHoldReady)
}

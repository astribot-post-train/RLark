package stationops

import (
	"context"
	"encoding/json"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/kubewrite"
)

// RestartQueue reserves a Node instance before accepting its restart. The
// reservation is shared by gateway replicas and survives a lost HTTP response.
type RestartQueue struct {
	Commands     KubernetesJournal
	Reservations coreclient.ConfigMapInterface
	Members      MemberClients
}

// republishWindow is how long a retry may still publish the command of its reservation.
const republishWindow = 5 * time.Second

type restartReservation struct {
	Command Command   `json:"command"`
	At      time.Time `json:"at"`
}

func (reservation *restartReservation) record() string {
	text, _ := json.Marshal(reservation)
	return string(text)
}

func (q RestartQueue) Submit(ctx context.Context, command Command, at time.Time) (bool, error) {
	found, err := q.Commands.recorded(ctx, command)
	if err != nil || found {
		return false, err
	}
	next := restartReservation{Command: command, At: at}
	if err := q.reserve(ctx, &next); err != nil {
		// A racing retry may have already completed the original publish.
		if found, check := q.Commands.recorded(ctx, command); found || check != nil {
			return false, check
		}
		return false, err
	}
	return q.Commands.Submit(ctx, command, next.At)
}

// reserve writes next as its Node's reservation, or takes the time of the same command's earlier one.
func (q RestartQueue) reserve(ctx context.Context, next *restartReservation) error {
	name := commandName(Request{Target: next.Command.Target}) + "-restart"
	template := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name}}
	return kubewrite.Amend(ctx, q.Reservations, template, func(record *corev1.ConfigMap) error {
		var previous restartReservation
		switch {
		case record.Data == nil: // the first restart of this Node instance
			if _, err := q.currentNode(ctx, next.Command); err != nil {
				return err
			}
		case json.Unmarshal([]byte(record.Data["reservation"]), &previous) != nil:
			return ErrConflict
		case previous.Command == next.Command:
			// A retry can finish publishing the command after a partial failure.
			// An old retry cannot publish fresh motion intent.
			if time.Since(previous.At) >= republishWindow {
				return errStale
			}
			next.At = previous.At
			return nil
		default:
			if err := q.released(ctx, previous); err != nil {
				return err
			}
		}
		record.Data = map[string]string{"reservation": next.record()}
		return nil
	})
}

func (q RestartQueue) currentNode(ctx context.Context, cmd Command) (*corev1.Node, error) {
	member, err := q.Members.MemberClient(ctx, cmd.ClusterID)
	if err != nil {
		return nil, err
	}
	robot := MemberRobot{Nodes: member.CoreV1().Nodes(), Name: cmd.Name}
	node, err := robot.read(ctx, cmd.NodeUID)
	if err != nil {
		return nil, err
	}
	if node.Labels[stationRestartReady] != cmd.NodeUID {
		return nil, ErrTarget
	}
	return node, nil
}

// released refuses while the restart of a reservation may still be delivered or run.
func (q RestartQueue) released(ctx context.Context, previous restartReservation) error {
	cmd := previous.Command
	node, err := q.currentNode(ctx, cmd)
	if err != nil {
		return err
	}
	token := restartToken(cmd.NodeUID, cmd.ID)
	// Allow recovery after a reservation that never reached the Node. The
	// dispatch window and the conditional member write have both closed.
	neverDelivered := time.Since(previous.At) > deliveryOver && node.Labels[stationLabelPrefix+"restart"] != token
	if !neverDelivered && !restartReported(node.Labels, token) {
		return errRestartPending
	}
	return nil
}

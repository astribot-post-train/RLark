package stationops

import (
	"context"
	"encoding/json"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/retry"
)

// RestartQueue reserves a Node instance before accepting its restart. The
// reservation is shared by gateway replicas and survives a lost HTTP response.
type RestartQueue struct {
	Commands     KubernetesJournal
	Reservations coreclient.ConfigMapInterface
	Members      MemberClients
}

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
	err = retry.OnError(retry.DefaultBackoff, func(err error) bool {
		return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
	}, func() error { return q.reserve(ctx, &next) })
	if err != nil {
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
	command := next.Command
	name := commandName(Request{Target: command.Target}) + "-restart"
	current, err := q.Reservations.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return q.reserveFirst(ctx, name, next)
	}
	if err != nil {
		return err
	}
	var previous restartReservation
	if json.Unmarshal([]byte(current.Data["reservation"]), &previous) != nil ||
		previous.At.IsZero() || previous.Command.Target != command.Target || !previous.Command.Request.valid() {
		return ErrConflict
	}
	if previous.Command == command {
		// A retry can finish publishing the command after a partial failure.
		// An old retry cannot publish fresh motion intent.
		if time.Since(previous.At) >= 5*time.Second {
			return errStale
		}
		next.At = previous.At
		return nil
	}
	released, err := q.released(ctx, previous)
	if err != nil {
		return err
	}
	if !released {
		return errRestartPending
	}
	current.Data["reservation"] = next.record()
	_, err = q.Reservations.Update(ctx, current, metav1.UpdateOptions{})
	return err
}

// reserveFirst makes the Node's reservation, unless a restart that no reservation tells of is still pending on it.
func (q RestartQueue) reserveFirst(ctx context.Context, name string, next *restartReservation) error {
	node, err := q.currentNode(ctx, next.Command)
	if err != nil {
		return err
	}
	labels := node.Labels
	marker, markedUID := labels[stationLabelPrefix+"restart"], labels[stationLabelPrefix+"restart-uid"]
	ended := labels[restartCompletedLabel] == marker || labels[restartExpiredLabel] == marker
	if marker != "" && markedUID == next.Command.NodeUID && !ended {
		return errRestartPending
	}
	_, err = q.Reservations.Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Data:       map[string]string{"reservation": next.record()},
	}, metav1.CreateOptions{})
	return err
}

func (q RestartQueue) currentNode(ctx context.Context, cmd Command) (*corev1.Node, error) {
	member, err := q.Members.MemberClient(ctx, cmd.ClusterID)
	if err != nil {
		return nil, err
	}
	robot := MemberRobot{Nodes: member.CoreV1().Nodes(), Name: cmd.Name}
	node, err := robot.read(ctx)
	if err != nil {
		return nil, err
	}
	if string(node.UID) != cmd.NodeUID || node.Labels[stationRestartReady] != cmd.NodeUID {
		return nil, ErrTarget
	}
	return node, nil
}

func (q RestartQueue) released(ctx context.Context, previous restartReservation) (bool, error) {
	cmd := previous.Command
	node, err := q.currentNode(ctx, cmd)
	if err != nil {
		return false, err
	}
	token := restartToken(cmd.NodeUID, cmd.ID)
	labels := node.Labels
	if labels[restartCompletedLabel] == token || labels[restartExpiredLabel] == token {
		return true, nil
	}
	// Allow recovery after a reservation that never reached the Node. The
	// dispatch window and the conditional member write have both closed.
	return time.Since(previous.At) > time.Minute &&
		labels[stationLabelPrefix+"restart"] != token, nil
}

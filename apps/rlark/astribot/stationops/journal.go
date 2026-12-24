package stationops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/utils/ptr"
)

type KubernetesJournal struct {
	// Commands must be a client scoped to a namespace dedicated to these
	// operations. Immutable records can be read by a separate executor.
	Commands coreclient.ConfigMapInterface
}

const commandLabel = "station.rlark.io/robot-operation"
const commandDataKey = "command.json"
const issuedDataKey = "issued-at"

const (
	// deliveryWindow is how long after it was issued a command may still be sent to its robot.
	deliveryWindow = 45 * time.Second
	// deliveryOver is when a command sent at the end of its window has been written, or never will be.
	deliveryOver = time.Minute
	// clockTolerance is how far the clocks of the gateway, the dispatcher and the API server may differ.
	clockTolerance = 5 * time.Second
)

func commandName(request Request) string {
	sum := sha256.Sum256([]byte(request.ClusterID + "\x00" + request.NodeUID + "\x00" + request.ID))
	return "station-command-" + hex.EncodeToString(sum[:])
}

// writtenMeanwhile says that another writer made or changed the record between its read and this write.
func writtenMeanwhile(err error) bool {
	return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
}

func (j KubernetesJournal) Submit(ctx context.Context, command Command, at time.Time) (bool, error) {
	content, _ := json.Marshal(command)
	entry := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:   commandName(command.Request),
			Labels: map[string]string{commandLabel: "true"},
		},
		Immutable: ptr.To(true),
		Data:      map[string]string{commandDataKey: string(content), issuedDataKey: at.Format(time.RFC3339Nano)},
	}
	_, err := j.Commands.Create(ctx, entry, metav1.CreateOptions{})
	if err == nil {
		return true, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return false, fmt.Errorf("create robot command: %w", err)
	}
	found, err := j.recorded(ctx, command)
	if err == nil && !found {
		return false, ErrConflict
	}
	return false, err
}

func (j KubernetesJournal) recorded(ctx context.Context, command Command) (bool, error) {
	existing, err := j.Commands.Get(ctx, commandName(command.Request), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read existing robot command: %w", err)
	}
	stored, issued, ok := readCommand(existing)
	if !ok || stored != command {
		return false, ErrConflict
	}
	if time.Since(issued) > deliveryWindow {
		return false, errStale
	}
	return true, nil
}

// readCommand is the command a record holds and when it was issued; not ok when the record is not one Submit made.
func readCommand(record *corev1.ConfigMap) (command Command, issued time.Time, ok bool) {
	issued, err := time.Parse(time.RFC3339Nano, record.Data[issuedDataKey])
	if err != nil || !ptr.Deref(record.Immutable, false) {
		return command, issued, false
	}
	err = json.Unmarshal([]byte(record.Data[commandDataKey]), &command)
	return command, issued, err == nil
}

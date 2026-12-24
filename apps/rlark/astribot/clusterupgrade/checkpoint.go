package clusterupgrade

import (
	"context"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	core "k8s.io/client-go/kubernetes/typed/core/v1"
)

const CheckpointConfigMap = "rlark-agent-upgrade-checkpoint"

// ConfigMapCheckpoint binds persisted state to the immutable child Job UID.
// The member lease's exclusive holder is the only caller allowed to save.
type ConfigMapCheckpoint struct {
	ConfigMaps core.ConfigMapInterface
	JobUID     string
	CheckLease func(context.Context) error
}

func (s ConfigMapCheckpoint) Load(ctx context.Context) (Checkpoint, bool, error) {
	object, err := s.ConfigMaps.Get(ctx, CheckpointConfigMap, metav1.GetOptions{})
	if err != nil {
		return Checkpoint{}, false, err
	}
	return ReadCheckpoint(object, s.JobUID)
}

// ReadCheckpoint decodes a checkpoint only for the supplied attempt UID.
func ReadCheckpoint(object *corev1.ConfigMap, jobUID string) (Checkpoint, bool, error) {
	if object.Data["jobUID"] != jobUID {
		return Checkpoint{}, false, nil
	}
	var value Checkpoint
	err := json.Unmarshal([]byte(object.Data["snapshot.json"]), &value)
	return value, err == nil, err
}

func (s ConfigMapCheckpoint) Save(ctx context.Context, state Checkpoint) error {
	object, err := s.ConfigMaps.Get(ctx, CheckpointConfigMap, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if object.Data == nil {
		object.Data = make(map[string]string)
	}
	saved, exists, err := ReadCheckpoint(object, s.JobUID)
	if err != nil {
		return err
	}
	if exists && saved == state {
		// A previous update may have committed before its response was lost.
		return s.CheckLease(ctx)
	}
	payload, _ := json.Marshal(state)
	object.Data["jobUID"] = s.JobUID
	object.Data["snapshot.json"] = string(payload)
	if err := s.CheckLease(ctx); err != nil {
		return err
	}
	_, err = s.ConfigMaps.Update(ctx, object, metav1.UpdateOptions{})
	if apierrors.IsConflict(err) {
		return fmt.Errorf("upgrade checkpoint changed while saving: %w", err)
	}
	return err
}

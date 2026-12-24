package imageupgrade

import (
	"context"
	"encoding/json"

	corev1 "k8s.io/api/core/v1"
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

func (s ConfigMapCheckpoint) Load(ctx context.Context) (*Checkpoint, error) {
	object, err := s.ConfigMaps.Get(ctx, CheckpointConfigMap, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	return ReadCheckpoint(object, s.JobUID)
}

// ReadCheckpoint decodes the checkpoint of the attempt jobUID; nil when object holds none of it.
func ReadCheckpoint(object *corev1.ConfigMap, jobUID string) (*Checkpoint, error) {
	if object.Data["jobUID"] != jobUID {
		return nil, nil
	}
	var value Checkpoint
	err := json.Unmarshal([]byte(object.Data["snapshot.json"]), &value)
	return &value, err
}

func (s ConfigMapCheckpoint) Save(ctx context.Context, state Checkpoint) error {
	object, err := s.ConfigMaps.Get(ctx, CheckpointConfigMap, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if object.Data == nil {
		object.Data = make(map[string]string)
	}
	saved, err := ReadCheckpoint(object, s.JobUID)
	if err != nil {
		return err
	}
	if saved != nil && *saved == state {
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
	return err
}

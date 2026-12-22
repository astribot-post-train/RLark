package stationops

import (
	"context"
	"encoding/json"
	"errors"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
)

type KubernetesExecutionJournal struct {
	// Results is scoped to a namespace for device-side execution claims.
	Results coreclient.ConfigMapInterface
}

const stateKey = "state"
const executionSuffix = "-execution"

func executionName(request Request) string {
	return commandName(request) + executionSuffix
}

func (j KubernetesExecutionJournal) Lookup(ctx context.Context, request Request) (ExecutionState, error) {
	result, err := j.Results.Get(ctx, executionName(request), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return ExecutionPending, nil
	}
	if err != nil {
		return "", err
	}
	return readExecution(result, request)
}

func (j KubernetesExecutionJournal) Claim(ctx context.Context, request Request) (ExecutionState, bool, error) {
	data, err := json.Marshal(request)
	if err != nil {
		return "", false, err
	}
	_, err = j.Results.Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:   executionName(request),
			Labels: map[string]string{"station.rlark.io/robot-execution": "true"},
		},
		Data: map[string]string{"request.json": string(data), stateKey: string(ExecutionExecuting)},
	}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		state, err := j.Lookup(ctx, request)
		return state, false, err
	}
	if err != nil {
		return "", false, err
	}
	return ExecutionExecuting, true, nil
}

func (j KubernetesExecutionJournal) Finish(ctx context.Context, request Request, state ExecutionState) error {
	if state != ExecutionSucceeded && state != ExecutionRefused {
		return errors.New("invalid station execution finish")
	}
	result, err := j.Results.Get(ctx, executionName(request), metav1.GetOptions{})
	if err != nil {
		return err
	}
	current, err := readExecution(result, request)
	if err != nil || current == state {
		return err
	}
	if current != ExecutionExecuting {
		return ErrConflict
	}
	result.Data[stateKey] = string(state)
	_, err = j.Results.Update(ctx, result, metav1.UpdateOptions{})
	return err
}

func (j KubernetesExecutionJournal) Forget(ctx context.Context, command string) error {
	err := j.Results.Delete(ctx, command+executionSuffix, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

func readExecution(result *corev1.ConfigMap, request Request) (ExecutionState, error) {
	var stored Request
	if result.Labels["station.rlark.io/robot-execution"] != "true" ||
		json.Unmarshal([]byte(result.Data["request.json"]), &stored) != nil || stored != request {
		return "", ErrConflict
	}
	state := ExecutionState(result.Data[stateKey])
	switch state {
	case ExecutionExecuting, ExecutionSucceeded, ExecutionRefused:
		return state, nil
	default:
		return "", errors.New("invalid stored station execution state")
	}
}

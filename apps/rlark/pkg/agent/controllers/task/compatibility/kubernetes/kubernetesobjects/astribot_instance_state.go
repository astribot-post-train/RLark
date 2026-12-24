package kubernetesobjects

import (
	"cmp"
	"encoding/json"

	corev1 "k8s.io/api/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/runtime"
)

// scopeState is the scope of the one condition that carries an InstanceState, as JSON in its message: the
// runtime-neutral Instance has no field for it.
const scopeState = "per-node-state"

// taskContainer is the container that runs the Task; the others are the platform's or beside it.
const taskContainer = "main"

// InstanceNode is the node of a per-node Task's instance.
type InstanceNode struct {
	Name string
	// NotReady: the node is down, or no longer exists. It tells an instance that is down from one whose node is: a
	// per-node Task does not wait for nodes that are switched off.
	NotReady bool
	// InUse: the node is in use, or has not said that it is idle. An instance that updates only when idle waits for
	// it without holding the Task back.
	InUse bool
}

// InstanceState is what a per-node Task's instance reports beside its phase.
type InstanceState struct {
	Node InstanceNode
	// Revision is the template generation the instance was made from; it tells updated from old.
	Revision string
	Image    string
	Ready    bool
	// Waiting is why the first container that does not run waits or ended.
	Waiting string
}

// InstanceStateConditions carry the state of a DaemonSet's Pod on node; a Pod of another carrier has none.
func InstanceStateConditions(pod *corev1.Pod, node InstanceNode) []agentruntime.InstanceCondition {
	revision, ofDaemonSet := pod.Labels[rollout.TemplateGenerationLabel]
	if !ofDaemonSet {
		return nil
	}
	state := InstanceState{Node: node, Revision: revision, Ready: rollout.PodReady(pod)}
	for _, container := range pod.Spec.Containers {
		if container.Name == taskContainer {
			state.Image = container.Image
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if waiting := status.State.Waiting; waiting != nil {
			state.Waiting = cmp.Or(state.Waiting, waiting.Reason)
		}
		if terminated := status.State.Terminated; terminated != nil {
			state.Waiting = cmp.Or(state.Waiting, terminated.Reason)
		}
	}
	return []agentruntime.InstanceCondition{state.Condition(pod.Name)}
}

// Condition is the condition that carries the state of the instance of that name.
func (s InstanceState) Condition(instance string) agentruntime.InstanceCondition {
	data, _ := json.Marshal(s)
	return agentruntime.InstanceCondition{Source: "kubernetes", Scope: scopeState, Subject: instance, Message: string(data)}
}

// ReadInstanceState returns the state a per-node Task's instance carries.
func ReadInstanceState(instance agentruntime.Instance) InstanceState {
	var state InstanceState
	for _, condition := range instance.Conditions {
		if condition.Scope == scopeState {
			_ = json.Unmarshal([]byte(condition.Message), &state)
		}
	}
	return state
}

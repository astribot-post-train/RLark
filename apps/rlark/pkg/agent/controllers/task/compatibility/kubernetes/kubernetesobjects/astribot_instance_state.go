package kubernetesobjects

import (
	"cmp"

	corev1 "k8s.io/api/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/runtime"
)

// InstanceScopeInstance is the scope of a condition about the instance itself, its Pod's events among them.
const InstanceScopeInstance = "instance"

// The other scopes and the reasons of the conditions that carry a per-node instance's state. The runtime-neutral
// Instance has no fields for it: InstanceStateConditions writes them, ReadInstanceState reads them. Which node an
// instance is on and why its containers wait come from the provider's own conditions (podInstance).
const (
	scopeNode      = "node"
	scopeContainer = "container"
	scopeRevision  = "revision"
	scopeImage     = "image"

	reasonNodeNotReady  = "NotReady"
	reasonNodeInUse     = "InUse"
	reasonInstanceReady = "Ready"
)

// taskContainer is the container that runs the Task; the others are the platform's or beside it.
const taskContainer = "main"

// InstanceNode is what a per-node Task's instance reports of its node.
type InstanceNode struct {
	// NotReady: the node is down, or no longer exists. It tells an instance that is down from one whose node is: a
	// per-node Task does not wait for nodes that are switched off.
	NotReady bool
	// InUse is the node's in-use annotation ("not reported" when the node has none): an instance that updates only
	// when idle waits for it without holding the Task back.
	InUse string
}

// InstanceStateConditions are a per-node instance's node state, template generation (tells updated from old),
// readiness and images.
func InstanceStateConditions(pod *corev1.Pod, node InstanceNode) []agentruntime.InstanceCondition {
	var conditions []agentruntime.InstanceCondition
	add := func(scope, subject, reason, message string) {
		conditions = append(conditions, agentruntime.InstanceCondition{Source: "kubernetes", Scope: scope, Subject: subject, Reason: reason, Message: message})
	}
	if node.NotReady {
		add(scopeNode, pod.Spec.NodeName, reasonNodeNotReady, "")
	}
	if node.InUse != "" {
		add(scopeNode, pod.Spec.NodeName, reasonNodeInUse, node.InUse)
	}
	if generation, found := pod.Labels[rollout.TemplateGenerationLabel]; found {
		add(scopeRevision, pod.Name, "", generation)
	}
	if rollout.PodReady(pod) {
		add(InstanceScopeInstance, pod.Name, reasonInstanceReady, "")
	}
	for _, container := range pod.Spec.Containers {
		add(scopeImage, container.Name, "", container.Image)
	}
	return conditions
}

// InstanceState is what a per-node Task's instance reports through its conditions.
type InstanceState struct {
	Node, Image, Revision, Waiting string
	NodeReady, NodeInUse, Ready    bool
}

// ReadInstanceState reads an instance's conditions; Waiting is the reason of the first container that waits.
func ReadInstanceState(instance agentruntime.Instance) InstanceState {
	state := InstanceState{NodeReady: true}
	for _, condition := range instance.Conditions {
		switch condition.Scope {
		case scopeNode:
			state.Node = cmp.Or(state.Node, condition.Subject)
			state.NodeReady = state.NodeReady && condition.Reason != reasonNodeNotReady
			state.NodeInUse = state.NodeInUse || condition.Reason == reasonNodeInUse
		case scopeRevision:
			state.Revision = condition.Message
		case scopeImage:
			if condition.Subject == taskContainer {
				state.Image = condition.Message
			}
		case InstanceScopeInstance:
			state.Ready = state.Ready || condition.Reason == reasonInstanceReady
		case scopeContainer:
			state.Waiting = cmp.Or(state.Waiting, condition.Reason)
		}
	}
	return state
}

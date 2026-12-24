package kubernetesobjects

import (
	"cmp"

	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/runtime"
)

// The conditions in which a Kubernetes instance tells of itself: what each is about (its scope) and, where the
// Runtime Provider chooses it, the reason. The runtime-neutral Instance has no fields for them.
const (
	InstanceScopeNode      = "node"
	InstanceScopeInstance  = "instance"
	InstanceScopeContainer = "container"
	// InstanceScopeRevision and InstanceScopeImage: the message is the Pod's template generation, a container's image.
	InstanceScopeRevision = "revision"
	InstanceScopeImage    = "image"

	InstanceNodeNotReady = "NotReady"
	InstanceNodeInUse    = "InUse"
	InstanceReady        = "Ready"
)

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
		case InstanceScopeNode:
			switch condition.Reason {
			case InstanceNodeNotReady:
				state.NodeReady = false
			case InstanceNodeInUse:
				state.NodeInUse = true
			default:
				state.Node = condition.Subject
			}
		case InstanceScopeRevision:
			state.Revision = condition.Message
		case InstanceScopeImage:
			if condition.Subject == "main" {
				state.Image = condition.Message
			}
		case InstanceScopeInstance:
			state.Ready = state.Ready || condition.Reason == InstanceReady
		case InstanceScopeContainer:
			state.Waiting = cmp.Or(state.Waiting, condition.Reason)
		}
	}
	return state
}

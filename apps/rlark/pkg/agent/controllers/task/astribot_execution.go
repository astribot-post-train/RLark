package task

import (
	"cmp"
	"sort"

	corev1 "k8s.io/api/core/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	raykubernetes "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/coordination"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/coordination/coordinator"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/host"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/runtime"
)

// statusFromReconcile is the status a full reconcile of a per-node or run-once Task reports. A run-once Task may end
// while the Agent is away, and nothing of it changes after that for the targeted observation to report.
func statusFromReconcile(result coordinator.ReconcileResult, snapshot coordination.TaskSnapshot) *host.StatusIntent {
	observed := result.Evaluation
	observation := host.TaskObservation{Nodes: instanceNodes(observed.Instances)}
	switch snapshot.CarrierSelector.Type {
	case taskapi.CarrierTypeKubernetesDaemonSet:
		observation.Instances = perNodeInstances(observed.Instances)
	case taskapi.CarrierTypeKubernetesJob:
	default:
		return nil
	}
	return &host.StatusIntent{
		ObjectUID: snapshot.Identity.ObjectUID, Generation: snapshot.Identity.Generation,
		Phase: string(observed.Observation.Phase), MessageSet: true, Message: observed.Observation.Message,
		ObservedSet: true, Observed: observation,
		Priority: host.StatusPriorityWorkload,
	}
}

// keepFinished leaves a finished run-once Task as it is. It holds no node, so a drain that asked it to stop is done.
func keepFinished(task *rlarkv1alpha1.Task) host.LifecycleDecision {
	intent := host.IntentForTask(task, task.Status.Phase, task.Status.Message, task.Status.ObservedNodes, host.StatusPriorityLifecycle)
	intent.Observed.DrainRequests = host.StoppedTaskDrainStatuses(task)
	return host.LifecycleDecision{Action: host.LifecycleWait, Reason: "RunOnceFinished", Status: &intent, Retry: host.RetryDirective{Class: host.RetryOnChange}}
}

// perNodeInstances projects a per-node Task's observed Pods into its status instances, sorted by node.
func perNodeInstances(instances agentruntime.InstanceSnapshot) []rlarkv1alpha1.TaskInstanceStatus {
	result := make([]rlarkv1alpha1.TaskInstanceStatus, 0, len(instances.Instances))
	for _, instance := range instances.Instances {
		result = append(result, perNodeInstance(instance))
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Node != result[j].Node {
			return result[i].Node < result[j].Node
		}
		return result[i].Name < result[j].Name
	})
	return result
}

// perNodeInstance projects one instance. Of one on a node that is not Ready the message says only that: it does not
// count toward the Task's phase.
func perNodeInstance(instance agentruntime.Instance) rlarkv1alpha1.TaskInstanceStatus {
	state := kubernetesobjects.ReadInstanceState(instance)
	phase, message := perNodePhase(instance, state)
	if state.Node.NotReady {
		message = "node not ready"
	}
	return rlarkv1alpha1.TaskInstanceStatus{Name: instance.Name, Phase: phase, Message: message, Node: state.Node.Name, Image: state.Image}
}

// perNodePhase: an instance is Running when its Pod runs and is ready, Failed when a container cannot start or keeps
// crashing, and Pending with the reason otherwise.
func perNodePhase(instance agentruntime.Instance, state kubernetesobjects.InstanceState) (rlarkv1alpha1.TaskInstancePhase, string) {
	single := agentruntime.InstanceSnapshot{Instances: []agentruntime.Instance{instance}}
	if failure, failed := raykubernetes.InstanceFailureMessage(single); failed {
		return rlarkv1alpha1.TaskInstanceFailed, failure
	}
	running := instance.Phase == agentruntime.InstancePhase(corev1.PodRunning)
	if running && state.Ready {
		return rlarkv1alpha1.TaskInstanceRunning, ""
	}
	if reason, held := raykubernetes.PendingReason(single); held {
		return rlarkv1alpha1.TaskInstancePending, reason
	}
	if running {
		return rlarkv1alpha1.TaskInstancePending, cmp.Or(state.Waiting, "not ready")
	}
	return rlarkv1alpha1.TaskInstancePending, state.Waiting
}

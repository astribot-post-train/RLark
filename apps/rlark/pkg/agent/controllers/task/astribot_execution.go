package task

import (
	"sort"

	corev1 "k8s.io/api/core/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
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

// runOnceFinished: a run-once Task that ended is never run again, also when its Job is gone.
func runOnceFinished(task *rlarkv1alpha1.Task) bool {
	return task.Spec.Workload.Carrier.Type == taskapi.CarrierTypeKubernetesJob &&
		(task.Status.Phase == rlarkv1alpha1.TaskPhaseSucceeded || task.Status.Phase == rlarkv1alpha1.TaskPhaseFailed)
}

// keepFinished leaves a finished run-once Task as it is. It holds no node, so a drain that asked it to stop is done.
func keepFinished(task *rlarkv1alpha1.Task) host.LifecycleDecision {
	intent := host.IntentForTask(task, task.Status.Phase, task.Status.Message, task.Status.ObservedNodes, host.StatusPriorityLifecycle)
	intent.Observed.DrainRequests = host.StoppedTaskDrainStatuses(task)
	return host.LifecycleDecision{Action: host.LifecycleWait, Reason: "RunOnceFinished", Status: &intent, Retry: host.RetryDirective{Class: host.RetryOnChange}}
}

// perNodeInstances projects a per-node Task's observed Pods into its status
// instances, sorted by node. An instance is Running when its Pod runs and is
// ready, Failed when a container cannot start or keeps crashing, and Pending
// otherwise. An instance on a node that is not Ready says so in its message:
// it does not count toward the Task's phase.
func perNodeInstances(instances agentruntime.InstanceSnapshot) []rlarkv1alpha1.TaskInstanceStatus {
	result := make([]rlarkv1alpha1.TaskInstanceStatus, 0, len(instances.Instances))
	for _, instance := range instances.Instances {
		status := rlarkv1alpha1.TaskInstanceStatus{Name: instance.Name, Phase: rlarkv1alpha1.TaskInstancePending}
		ready, nodeReady, waiting := false, true, ""
		for _, condition := range instance.Conditions {
			switch {
			case condition.Scope == "node" && condition.Reason == "NotReady":
				nodeReady = false
			case condition.Scope == "node":
				status.Node = condition.Subject
			case condition.Scope == "image" && condition.Subject == "main":
				status.Image = condition.Message
			case condition.Scope == "instance" && condition.Reason == "Ready":
				ready = true
			case condition.Scope == "container" && waiting == "":
				waiting = condition.Reason
			}
		}
		single := agentruntime.InstanceSnapshot{Instances: []agentruntime.Instance{instance}}
		if failure, found := raykubernetes.InstanceFailureMessage(single); found {
			status.Phase, status.Message = rlarkv1alpha1.TaskInstanceFailed, failure
		} else if ready && instance.Phase == agentruntime.InstancePhase(corev1.PodRunning) {
			status.Phase = rlarkv1alpha1.TaskInstanceRunning
		} else if reason, found := raykubernetes.PendingReason(single); found {
			status.Message = reason
		} else if waiting != "" {
			status.Message = waiting
		} else if instance.Phase == agentruntime.InstancePhase(corev1.PodRunning) {
			status.Message = "not ready"
		}
		if !nodeReady {
			status.Message = "node not ready"
		}
		result = append(result, status)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Node != result[j].Node {
			return result[i].Node < result[j].Node
		}
		return result[i].Name < result[j].Name
	})
	return result
}

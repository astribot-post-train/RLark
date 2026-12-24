package kubernetes

import (
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/runtime"
)

// DaemonSetStatusPhase projects a per-node Task's DaemonSet and its instances: Running when every instance on a Ready
// node runs the current template and is ready, Pending while one is updated, started or keeps failing. None fails the
// Task: the DaemonSet keeps restarting a failing one.
func DaemonSetStatusPhase(daemonSet *appsv1.DaemonSet, instances agentruntime.InstanceSnapshot) (rlarkv1alpha1.TaskPhase, string) {
	if daemonSet.Status.ObservedGeneration < daemonSet.Generation {
		return rlarkv1alpha1.TaskPhasePending, ""
	}
	// An annotation that does not parse is the zero policy here; the rollout controller reports it.
	rollout, _ := rlarkv1alpha1.ParseRolloutPolicy(daemonSet.Annotations[rlarkv1alpha1.RolloutAnnotation])
	count, failure := countPerNode(instances, daemonSet.Annotations[appsv1.DeprecatedTemplateGeneration], rollout.WhenIdle)
	switch {
	case failure != "":
		return rlarkv1alpha1.TaskPhasePending, failure
	case count.current+count.waitingForIdle < count.onReadyNodes:
		return rlarkv1alpha1.TaskPhasePending, fmt.Sprintf("%d of %d instances on ready nodes updated and available", count.current, count.onReadyNodes)
	case count.waitingForIdle > 0:
		return rlarkv1alpha1.TaskPhaseRunning, fmt.Sprintf("%d of %d instances on ready nodes wait for their nodes to be idle before they are updated", count.waitingForIdle, count.onReadyNodes)
	case count.offline > 0:
		return rlarkv1alpha1.TaskPhaseRunning, fmt.Sprintf("%d of %d instances on nodes that are not ready", count.offline, len(instances.Instances))
	case daemonSet.Status.DesiredNumberScheduled == 0:
		return rlarkv1alpha1.TaskPhaseRunning, "no node matches the Task's node selector"
	}
	return rlarkv1alpha1.TaskPhaseRunning, ""
}

// perNodeCount counts a per-node Task's instances: those whose node is not Ready (offline), and of the others the ones
// that are current and the ones that wait for their node to be idle.
type perNodeCount struct {
	offline, onReadyNodes, current, waitingForIdle int
}

// countPerNode counts the instances up to the first on a Ready node that fails, whose failure it returns.
func countPerNode(instances agentruntime.InstanceSnapshot, generation string, whenIdle bool) (count perNodeCount, failure string) {
	for _, instance := range instances.Instances {
		state := kubernetesobjects.ReadInstanceState(instance)
		if !state.NodeReady {
			count.offline++
			continue
		}
		if failure, found := InstanceFailureMessage(agentruntime.InstanceSnapshot{Instances: []agentruntime.Instance{instance}}); found {
			return count, failure
		}
		count.onReadyNodes++
		switch {
		case state.Revision == generation && state.Ready:
			count.current++
		case state.Ready && whenIdle && state.NodeInUse:
			// It is replaced when its node is idle, which may be hours away; until then the Task runs as it should.
			count.waitingForIdle++
		}
	}
	return count, ""
}

// JobStatusPhase projects a run-once Task's Job. Only the Job's own end is the
// Task's end: an instance that cannot start yet (an image that does not pull)
// holds the Task in Pending with the reason, since it may still start and
// succeed. An instance that ended while the Job has not is the Task running.
func JobStatusPhase(job *batchv1.Job, conditions []agentruntime.ObjectCondition, instances agentruntime.InstanceSnapshot) (rlarkv1alpha1.TaskPhase, string) {
	for _, condition := range job.Status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}
		switch condition.Type {
		case batchv1.JobComplete:
			return rlarkv1alpha1.TaskPhaseSucceeded, ""
		case batchv1.JobFailed:
			return rlarkv1alpha1.TaskPhaseFailed, condition.Message
		}
	}
	started := int32(0)
	for _, instance := range instances.Instances {
		if instance.Phase != agentruntime.InstancePhase(corev1.PodPending) {
			started++
		}
	}
	if started == *job.Spec.Completions {
		return rlarkv1alpha1.TaskPhaseRunning, ""
	}
	if failure, found := InstanceFailureMessage(instances); found {
		return rlarkv1alpha1.TaskPhasePending, failure
	}
	failure, _ := ObjectFailureMessage(conditions)
	return rlarkv1alpha1.TaskPhasePending, failure
}

// PendingReasons are the Pod events that say why an instance does not start,
// the first found winning: a volume that cannot be mounted (a missing
// host-path directory, a storage the node cannot reach) comes before a
// scheduling failure, since a Pod that has one was scheduled.
var PendingReasons = []string{"FailedMount", "FailedAttachVolume", "FailedScheduling"}

// PendingReason is why a pending instance does not start, as
// "<event reason>: <event message>", from the instances' event conditions.
func PendingReason(snapshot agentruntime.InstanceSnapshot) (string, bool) {
	for _, reason := range PendingReasons {
		for _, instance := range snapshot.Instances {
			found := slices.IndexFunc(instance.Conditions, func(condition agentruntime.InstanceCondition) bool {
				return condition.Scope == kubernetesobjects.InstanceScopeInstance && condition.Reason == reason
			})
			if found < 0 {
				continue
			}
			if message := instance.Conditions[found].Message; message != "" {
				return reason + ": " + message, true
			}
			return reason, true
		}
	}
	return "", false
}

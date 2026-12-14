package kubernetes

import (
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/runtime"
)

// InstanceState is what a per-node Task's instance reports through its conditions (perNodeConditions).
type InstanceState struct {
	Node, Image, Revision, Waiting string
	NodeReady, NodeInUse, Ready    bool
}

// ReadInstanceState reads an instance's conditions; Waiting is the reason of the first container that waits.
func ReadInstanceState(instance agentruntime.Instance) InstanceState {
	state := InstanceState{NodeReady: true}
	for _, condition := range instance.Conditions {
		switch {
		case condition.Scope == "node" && condition.Reason == "NotReady":
			state.NodeReady = false
		case condition.Scope == "node":
			state.Node, state.NodeInUse = condition.Subject, state.NodeInUse || condition.Reason == "InUse"
		case condition.Scope == "revision":
			state.Revision = condition.Message
		case condition.Scope == "image" && condition.Subject == "main":
			state.Image = condition.Message
		case condition.Scope == "instance" && condition.Reason == "Ready":
			state.Ready = true
		case condition.Scope == "container" && state.Waiting == "":
			state.Waiting = condition.Reason
		}
	}
	return state
}

// DaemonSetStatusPhase projects a per-node Task's DaemonSet and its instances. Only instances on Ready nodes
// count: the Task is Running when each runs the current template and is ready, Pending while one is updated,
// started or keeps failing; the DaemonSet keeps restarting a failing one, so none fails the Task. Where the Task
// updates only on idle nodes, an old instance on a node in use does not hold it back.
func DaemonSetStatusPhase(daemonSet *appsv1.DaemonSet, instances agentruntime.InstanceSnapshot) (rlarkv1alpha1.TaskPhase, string) {
	if daemonSet.Status.ObservedGeneration < daemonSet.Generation {
		return rlarkv1alpha1.TaskPhasePending, ""
	}
	generation := daemonSet.Annotations[appsv1.DeprecatedTemplateGeneration]
	// An annotation that does not parse is the zero policy here; the rollout controller reports it.
	rollout, _ := rlarkv1alpha1.ParseRolloutPolicy(daemonSet.Annotations[rlarkv1alpha1.RolloutAnnotation])
	whenIdle := rollout.WhenIdle
	counted, current, offline, waiting := 0, 0, 0, 0
	for _, instance := range instances.Instances {
		state := ReadInstanceState(instance)
		if !state.NodeReady {
			offline++
			continue
		}
		if failure, found := InstanceFailureMessage(agentruntime.InstanceSnapshot{Instances: []agentruntime.Instance{instance}}); found {
			return rlarkv1alpha1.TaskPhasePending, failure
		}
		counted++
		switch {
		case state.Revision == generation && state.Ready:
			current++
		case state.Ready && whenIdle && state.NodeInUse:
			// The old version, working on a node that is in use: it is replaced
			// when the node is idle, which may be hours away, and until then the
			// Task runs as it should.
			waiting++
		}
	}
	switch {
	case current+waiting < counted:
		return rlarkv1alpha1.TaskPhasePending, fmt.Sprintf("%d of %d instances on ready nodes updated and available", current, counted)
	case waiting > 0:
		return rlarkv1alpha1.TaskPhaseRunning, fmt.Sprintf("%d of %d instances on ready nodes wait for their nodes to be idle before they are updated", waiting, counted)
	case offline > 0:
		return rlarkv1alpha1.TaskPhaseRunning, fmt.Sprintf("%d of %d instances on nodes that are not ready", offline, len(instances.Instances))
	case daemonSet.Status.DesiredNumberScheduled == 0:
		return rlarkv1alpha1.TaskPhaseRunning, "no node matches the Task's node selector"
	}
	return rlarkv1alpha1.TaskPhaseRunning, ""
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

// pendingReasons are the Pod events that say why an instance does not start,
// the first found winning: a volume that cannot be mounted (a missing
// host-path directory, a storage the node cannot reach) comes before a
// scheduling failure, since a Pod that has one was scheduled.
var pendingReasons = []string{"FailedMount", "FailedAttachVolume", "FailedScheduling"}

// PendingReason is why a pending instance does not start, as
// "<event reason>: <event message>", from the instances' event conditions.
func PendingReason(snapshot agentruntime.InstanceSnapshot) (string, bool) {
	for _, reason := range pendingReasons {
		for _, instance := range snapshot.Instances {
			for _, condition := range instance.Conditions {
				if condition.Scope != "instance" || condition.Reason != reason {
					continue
				}
				if condition.Message == "" {
					return reason, true
				}
				return reason + ": " + condition.Message, true
			}
		}
	}
	return "", false
}

package api

import rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"

const (
	CarrierTypeKubernetesDaemonSet = "rlinf.io/kubernetes-daemonset"
	CarrierTypeKubernetesJob       = "rlinf.io/kubernetes-job"
)

// KubernetesDaemonSetCarrierParametersV1 configures how a per-node Task's instances are replaced when it changes
// (rlarkv1alpha1.RolloutPolicy). An update never starts a second instance on a node before the old one is gone:
// per-node instances commonly hold the node's ports, devices and directories.
type KubernetesDaemonSetCarrierParametersV1 struct {
	rlarkv1alpha1.RolloutPolicy `json:",inline"`
}

// KubernetesJobCarrierParametersV1 configures the Job carrier of a run-once
// Task. Completions is how many instances run, all at the same time; one when
// absent.
type KubernetesJobCarrierParametersV1 struct {
	Completions *int32 `json:"completions,omitempty"`
}

// RunOnceFinished: a run-once Task that ended is never run again, also when its Job is gone. It holds no node, so a
// drain leaves it alone.
func RunOnceFinished(task *rlarkv1alpha1.Task) bool {
	return task.Spec.Workload.Carrier.Type == CarrierTypeKubernetesJob &&
		(task.Status.Phase == rlarkv1alpha1.TaskPhaseSucceeded || task.Status.Phase == rlarkv1alpha1.TaskPhaseFailed)
}

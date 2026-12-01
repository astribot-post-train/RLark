package kubernetes

import (
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// BuildDaemonSet compiles a per-node Task spec into a DaemonSet: one Pod on
// every node its template's node selector matches. The DaemonSet controller
// replaces nothing by itself (OnDelete): the cluster Agent deletes an outdated
// Pod as the rollout policy says (package rollout), and the DaemonSet
// controller then starts the new one, so a node never runs two instances of
// the Task at once.
func BuildDaemonSet(task *rlarkv1alpha1.Task, namespace string, spec *rlarkv1alpha1.TaskWorkloadSpec, policy rlarkv1alpha1.RolloutPolicy) *appsv1.DaemonSet {
	result := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:        task.Name,
			Namespace:   namespace,
			Annotations: WorkloadAnnotations(task),
		},
		Spec: appsv1.DaemonSetSpec{
			Selector: WorkloadSelector(task),
			Template: *spec.Template.DeepCopy(),
		},
	}
	rollout.Roll(result, policy)
	tenant.Inherit(task, result)
	return result
}

// BuildJob compiles a run-once Task spec into a Job whose Pods run at the same
// time and are never retried. Indexed gives each its rank. The failure policy
// changes nothing but the Job's message: with it the Job says which container
// failed with which exit code.
func BuildJob(task *rlarkv1alpha1.Task, namespace string, spec *rlarkv1alpha1.TaskWorkloadSpec, completions *int32) *batchv1.Job {
	result := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        task.Name,
			Namespace:   namespace,
			Annotations: WorkloadAnnotations(task),
		},
		Spec: batchv1.JobSpec{
			Completions:    completions,
			Parallelism:    completions,
			CompletionMode: utils.Ptr(batchv1.IndexedCompletion),
			BackoffLimit:   utils.Ptr(int32(0)),
			PodFailurePolicy: &batchv1.PodFailurePolicy{Rules: []batchv1.PodFailurePolicyRule{{
				Action:      batchv1.PodFailurePolicyActionFailJob,
				OnExitCodes: &batchv1.PodFailurePolicyOnExitCodesRequirement{Operator: batchv1.PodFailurePolicyOnExitCodesOpNotIn, Values: []int32{0}},
			}}},
			Template: *spec.Template.DeepCopy(),
		},
	}
	result.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyNever
	tenant.Inherit(task, result)
	return result
}

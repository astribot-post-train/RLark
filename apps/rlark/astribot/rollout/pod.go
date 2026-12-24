package rollout

import (
	"context"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// TemplateGenerationLabel is the label the DaemonSet controller gives each Pod:
// the template generation it was made from.
const TemplateGenerationLabel = "pod-template-generation"

// Outdated reports whether pod was made from an older template of daemonSet.
func Outdated(pod *corev1.Pod, daemonSet *appsv1.DaemonSet) bool {
	return pod.Labels[TemplateGenerationLabel] != daemonSet.Annotations[appsv1.DeprecatedTemplateGeneration]
}

// PodReady reports whether pod's Ready condition is true.
func PodReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// MayWaitForImage reports whether a Pod of workload may be waiting for an image: one of a DaemonSet that fails to
// pull it on a Ready node, any that is not ready of a Deployment or StatefulSet. Any other object waits for none.
func MayWaitForImage(ctx context.Context, reader client.Reader, workload client.Object) (bool, error) {
	switch workload := workload.(type) {
	case *appsv1.DaemonSet:
		return daemonSetWaitsForImage(ctx, reader, workload)
	case *appsv1.Deployment:
		return workload.Status.ReadyReplicas != workload.Status.Replicas, nil
	case *appsv1.StatefulSet:
		return workload.Status.ReadyReplicas != workload.Status.Replicas, nil
	}
	return false, nil
}

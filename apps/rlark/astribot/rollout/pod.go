package rollout

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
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

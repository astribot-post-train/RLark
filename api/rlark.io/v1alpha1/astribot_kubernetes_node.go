package v1alpha1

import corev1 "k8s.io/api/core/v1"

func KubernetesNodeReady(node *corev1.Node) bool {
	return KubernetesNodeReadiness(node) == corev1.ConditionTrue
}

// KubernetesNodeReadiness is the status of the Node's Ready condition, "" for a node that has reported none.
func KubernetesNodeReadiness(node *corev1.Node) corev1.ConditionStatus {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status
		}
	}
	return ""
}

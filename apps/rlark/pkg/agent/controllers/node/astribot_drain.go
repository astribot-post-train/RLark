package node

import corev1 "k8s.io/api/core/v1"

// podFinished: a run-once Task's Pod that ended holds no node, so a drain does not stop its Task.
func podFinished(pod *corev1.Pod) bool {
	return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
}

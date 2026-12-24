package rollout

import (
	"context"
	"fmt"
	"slices"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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
func PodReady(pod *corev1.Pod) bool { return podReadySince(pod) != nil }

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

// daemonSetWaitsForImage reports whether a Pod of daemonSet on a Ready node cannot pull an image. A Pod that is only starting
// (its robot was just switched on) or not ready for another reason does not count.
func daemonSetWaitsForImage(ctx context.Context, reader client.Reader, daemonSet *appsv1.DaemonSet) (bool, error) {
	var pods corev1.PodList
	if err := reader.List(ctx, &pods, client.InNamespace(daemonSet.Namespace), client.MatchingLabels(daemonSet.Spec.Selector.MatchLabels)); err != nil {
		return false, fmt.Errorf("list the DaemonSet's Pods: %w", err)
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if !slices.ContainsFunc(slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses), PullFails) {
			continue
		}
		var node corev1.Node
		if err := reader.Get(ctx, types.NamespacedName{Name: pod.Spec.NodeName}, &node); client.IgnoreNotFound(err) != nil {
			return false, fmt.Errorf("get node %s: %w", pod.Spec.NodeName, err)
		}
		// A node that is gone has no Ready condition.
		if rlarkv1alpha1.KubernetesNodeReady(&node) {
			return true, nil
		}
	}
	return false, nil
}

// PullFails reports whether the container waits for an image that could not be pulled.
func PullFails(status corev1.ContainerStatus) bool {
	waiting := status.State.Waiting
	return waiting != nil && (waiting.Reason == "ErrImagePull" || waiting.Reason == "ImagePullBackOff")
}

// podReadySince is when pod became ready, nil while it is not.
func podReadySince(pod *corev1.Pod) *metav1.Time {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
			return &condition.LastTransitionTime
		}
	}
	return nil
}

// podAvailable reports whether pod has been ready for minReadySeconds.
func podAvailable(pod *corev1.Pod, minReadySeconds int32, now time.Time) bool {
	since := podReadySince(pod)
	return pod.DeletionTimestamp == nil && since != nil && !since.Add(time.Duration(minReadySeconds)*time.Second).After(now)
}

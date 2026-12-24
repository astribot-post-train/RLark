package clusterupgrade

import (
	"context"
	"slices"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// rollingOut reports that the DaemonSet's controller works on image.
func rollingOut(ds *appsv1.DaemonSet, image string) bool {
	observed := ds.Status.ObservedGeneration >= ds.Generation && ds.Status.DesiredNumberScheduled > 0 && ds.Status.NumberMisscheduled == 0
	return observed && hasNodeAgentImage(ds.Spec.Template.Spec.Containers, image)
}

// fullyAvailable reports a completed rollout of image.
func fullyAvailable(ds *appsv1.DaemonSet, image string) bool {
	status := ds.Status
	return rollingOut(ds, image) && status.UpdatedNumberScheduled == status.DesiredNumberScheduled && status.NumberAvailable == status.DesiredNumberScheduled
}

func hasNodeAgentImage(containers []corev1.Container, image string) bool {
	return slices.ContainsFunc(containers, func(c corev1.Container) bool { return c.Name == nodeagent.Name && c.Image == image })
}

// observeAvailableNodeAgents accepts a rollout of image that only offline nodes still miss.
func observeAvailableNodeAgents(ctx context.Context, member kubernetes.Interface, ds *appsv1.DaemonSet, image string) (bool, error) {
	if fullyAvailable(ds, image) {
		return true, nil
	}
	if !rollingOut(ds, image) {
		return false, nil
	}
	selector, err := metav1.LabelSelectorAsSelector(ds.Spec.Selector)
	if err != nil {
		return false, err
	}
	pods, err := member.CoreV1().Pods(ds.Namespace).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return false, err
	}
	nodes, err := member.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	return onlineNodesRun(ds, image, pods.Items, nodes.Items), nil
}

// onlineNodesRun defers an unavailable node only when a current owned Pod proves
// this DaemonSet actually targets it. An online node must run the intended
// image and be Ready; a missing Pod cannot be counted as offline.
func onlineNodesRun(ds *appsv1.DaemonSet, image string, pods []corev1.Pod, nodes []corev1.Node) bool {
	nodesByName := typedobject.ByName(nodes)
	available := 0
	covered := make(map[string]bool)
	for _, pod := range pods {
		if !activeDaemonSetPod(&pod, ds) {
			continue
		}
		if covered[pod.Spec.NodeName] {
			return false
		}
		covered[pod.Spec.NodeName] = true
		node := nodesByName[pod.Spec.NodeName]
		if node == nil || node.DeletionTimestamp != nil {
			return false
		}
		readiness := rlarkv1alpha1.KubernetesNodeReadiness(node)
		if readiness == corev1.ConditionFalse || readiness == corev1.ConditionUnknown {
			continue
		}
		if readiness != corev1.ConditionTrue || !rollout.PodReady(&pod) || !hasNodeAgentImage(pod.Spec.Containers, image) {
			return false
		}
		available++
	}
	return available > 0 && len(covered) == int(ds.Status.DesiredNumberScheduled)
}

// activeDaemonSetPod is a scheduled, non-terminal Pod controlled by exactly this DaemonSet.
func activeDaemonSetPod(pod *corev1.Pod, ds *appsv1.DaemonSet) bool {
	return pod.Spec.NodeName != "" && metav1.IsControlledBy(pod, ds) &&
		pod.DeletionTimestamp == nil && pod.Status.Phase != corev1.PodFailed && pod.Status.Phase != corev1.PodSucceeded
}

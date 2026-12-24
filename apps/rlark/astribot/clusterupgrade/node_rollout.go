package clusterupgrade

import (
	"context"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// rollingOut reports that the DaemonSet's controller works on the image a spent
// grant declares, and which image that is.
func rollingOut(ds *appsv1.DaemonSet, grant NodeImageGrant) (string, bool) {
	image, known := declaredImage(grant)
	spent := known && grant.Phase != NodeImageApproved
	observed := ds.Status.ObservedGeneration >= ds.Generation && ds.Status.DesiredNumberScheduled > 0 && ds.Status.NumberMisscheduled == 0
	return image, spent && observed && hasNodeAgentImage(ds.Spec.Template.Spec.Containers, image)
}

// fullyAvailable reports a completed rollout of a spent grant's image.
func fullyAvailable(ds *appsv1.DaemonSet, grant NodeImageGrant) bool {
	_, rolling := rollingOut(ds, grant)
	status := ds.Status
	return rolling && status.UpdatedNumberScheduled == status.DesiredNumberScheduled && status.NumberAvailable == status.DesiredNumberScheduled
}

func hasNodeAgentImage(containers []corev1.Container, image string) bool {
	return slices.ContainsFunc(containers, func(c corev1.Container) bool { return c.Name == nodeagent.Name && c.Image == image })
}

// observeAvailableNodeAgents accepts a rollout that only offline nodes still miss.
func observeAvailableNodeAgents(ctx context.Context, member kubernetes.Interface, ds *appsv1.DaemonSet, grant NodeImageGrant) (bool, error) {
	if fullyAvailable(ds, grant) {
		return true, nil
	}
	image, rolling := rollingOut(ds, grant)
	if !rolling {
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
	nodesByName := make(map[string]*corev1.Node, len(nodes))
	for i := range nodes {
		nodesByName[nodes[i].Name] = &nodes[i]
	}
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
		switch nodeReady(nodesByName[pod.Spec.NodeName]) {
		case corev1.ConditionFalse, corev1.ConditionUnknown:
			continue
		case corev1.ConditionTrue:
		default:
			return false
		}
		if !podReady(&pod) || !hasNodeAgentImage(pod.Spec.Containers, image) {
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

func podReady(pod *corev1.Pod) bool {
	return slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
}

// nodeReady is the Ready status of a live Node, or "" for a missing or deleting one.
func nodeReady(node *corev1.Node) corev1.ConditionStatus {
	if node == nil || node.DeletionTimestamp != nil {
		return ""
	}
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status
		}
	}
	return ""
}

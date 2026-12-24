package release

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
)

// outOfService: why a node is out of service, "" when it is in. A cordoned node is one taken out of service; one
// that is not Ready keeps what it has until it is back. Neither holds a DaemonSet's rollout up.
func outOfService(node corev1.Node) string {
	if node.Spec.Unschedulable {
		return "cordoned"
	}
	if !rollout.NodeReady(&node) {
		return "not Ready"
	}
	return ""
}

// deploymentSettled: every replica is of the current template, runs image
// and is ready.
func deploymentSettled(ctx context.Context, member kubernetes.Interface, namespace, name, image string) (string, error) {
	deployment, err := member.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	status, replicas := deployment.Status, ptr.Deref(deployment.Spec.Replicas, 1)
	switch {
	case !slices.ContainsFunc(deployment.Spec.Template.Spec.Containers, func(container corev1.Container) bool { return container.Image == image }):
		return fmt.Sprintf("%s/%s does not run %s", namespace, name, short(image)), nil
	case status.ObservedGeneration < deployment.Generation:
		return fmt.Sprintf("%s/%s: generation %d not yet observed", namespace, name, deployment.Generation), nil
	case status.UpdatedReplicas != replicas || status.Replicas != replicas || status.ReadyReplicas != replicas:
		return fmt.Sprintf("%s/%s: %d of %d replicas updated, %d ready, %d in all", namespace, name, status.UpdatedReplicas, replicas, status.ReadyReplicas, status.Replicas), nil
	}
	return "", nil
}

// daemonSetSettled: every node the DaemonSet is for has a Pod, and on every node in service the Pod is of its current
// template, runs containers that are asStated and is ready. A node out of service (cordoned, not Ready, or gone) holds
// nobody up, nor does a Pod left on one: such a Pod is never confirmed gone.
func daemonSetSettled(ctx context.Context, member kubernetes.Interface, namespace, name string, asStated func(corev1.Container) bool) (string, error) {
	daemonSet, err := member.AppsV1().DaemonSets(namespace).Get(ctx, name, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err) && name == nodeAgentDaemon:
		return "the node agents' DaemonSet is not there", nil
	case apierrors.IsNotFound(err):
		// One of Station's the cluster does not run.
		return "", nil
	case err != nil:
		return "", err
	}
	if daemonSet.Status.ObservedGeneration < daemonSet.Generation {
		return fmt.Sprintf("%s/%s: generation %d not yet observed", namespace, name, daemonSet.Generation), nil
	}
	selector, err := metav1.LabelSelectorAsSelector(daemonSet.Spec.Selector)
	if err != nil {
		return "", err
	}
	pods, err := member.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return "", err
	}
	nodes, err := member.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	behind, withPod := podsBehind(pods.Items, nodes.Items, daemonSet, asStated)
	if len(behind) > 0 {
		return fmt.Sprintf("%s/%s not yet replaced and ready on %s", namespace, name, strings.Join(behind, ", ")), nil
	}
	// A Pod deleted and not made again yet is in no list. The DaemonSet controller makes one for a node that is off too.
	if missing := int(daemonSet.Status.DesiredNumberScheduled+daemonSet.Status.NumberMisscheduled) - withPod; missing > 0 {
		return fmt.Sprintf("%s/%s: %d nodes have no Pod yet", namespace, name, missing), nil
	}
	return "", nil
}

// podsBehind are the nodes in service whose Pod is not current, sorted, and how many nodes have a Pod at all.
func podsBehind(pods []corev1.Pod, nodes []corev1.Node, daemonSet *appsv1.DaemonSet, asStated func(corev1.Container) bool) (behind []string, withPod int) {
	inService := map[string]bool{}
	for _, node := range nodes {
		inService[node.Name] = outOfService(node) == ""
	}
	have := map[string]bool{}
	for _, pod := range pods {
		node, placed := podNode(pod)
		have[node] = true
		if !inService[node] || podCurrent(pod, daemonSet, asStated) {
			continue
		}
		if !placed {
			node += " (not placed)"
		}
		behind = append(behind, node)
	}
	slices.Sort(behind)
	return behind, len(have)
}

// podNode is the node a DaemonSet's Pod is on, or, when the scheduler found no room for it (placed is false), the one
// the DaemonSet controller made it for.
func podNode(pod corev1.Pod) (name string, placed bool) {
	if pod.Spec.NodeName != "" {
		return pod.Spec.NodeName, true
	}
	required := pod.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
	return required.NodeSelectorTerms[0].MatchFields[0].Values[0], false
}

// podCurrent: the Pod is ready, runs what is stated, and is of the DaemonSet's current template by the DaemonSet
// controller's own marks, which the cluster agent's rollout replaces Pods by.
func podCurrent(pod corev1.Pod, daemonSet *appsv1.DaemonSet, asStated func(corev1.Container) bool) bool {
	return rollout.PodReadySince(&pod) != nil &&
		pod.Labels[rollout.TemplateGenerationLabel] == daemonSet.Annotations[appsv1.DeprecatedTemplateGeneration] &&
		!slices.ContainsFunc(pod.Spec.Containers, func(container corev1.Container) bool { return !asStated(container) })
}

// printOutOfService prints the nodes the run leaves out of its reading back (outOfService).
func (r *Run) printOutOfService(ctx context.Context) error {
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		nodes, err := r.Site.Members[cluster].CoreV1().Nodes().List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}
		for _, node := range nodes.Items {
			if why := outOfService(node); why != "" {
				r.log.printf("  %s/%s is %s: left out of the read-back", cluster, node.Name, why)
			}
		}
	}
	return nil
}

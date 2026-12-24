package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

var ErrNodeIdentityChanged = errors.New("node identity changed")
var ErrNodeDrainBlocked = errors.New("node drain blocked")

const controlPlaneLabel = "node-role.kubernetes.io/control-plane"

// DrainWorker performs one retryable drain pass against the exact Node instance that was read.
// It never bypasses a disruption budget or deletes a Pod directly.
func DrainWorker(ctx context.Context, client kubernetes.Interface, node *corev1.Node) (bool, error) {
	if err := cordon(ctx, client, node); err != nil {
		return false, err
	}
	pods, err := podsToDrain(ctx, client, node.Name)
	if err != nil {
		return false, err
	}
	pods = slices.DeleteFunc(pods, func(pod corev1.Pod) bool {
		return pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
	})
	// Check every candidate before evicting any of them so an obvious blocker
	// cannot leave the node partially drained.
	for _, pod := range pods {
		// Local emptyDir data goes with the node being removed.
		if metav1.GetControllerOf(&pod) == nil {
			return false, fmt.Errorf("%w: pod %s/%s has no verified controller or UID", ErrNodeDrainBlocked, pod.Namespace, pod.Name)
		}
	}
	if len(pods) == 0 {
		return true, nil
	}
	// The pods were listed by the node's name: they are this Node's if it still has the name. An eviction is by the pod's UID.
	if _, err := exactNode(ctx, client, node.Name, node.UID, "recheck node before eviction"); err != nil {
		return false, err
	}
	for _, pod := range pods {
		if pod.DeletionTimestamp != nil {
			continue
		}
		if err := evict(ctx, client, pod); err != nil {
			return false, err
		}
	}
	return false, nil
}

func evict(ctx context.Context, client kubernetes.Interface, pod corev1.Pod) error {
	eviction := &policyv1.Eviction{
		ObjectMeta:    metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace},
		DeleteOptions: &metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &pod.UID}},
	}
	err := client.PolicyV1().Evictions(pod.Namespace).Evict(ctx, eviction)
	if apierrors.IsTooManyRequests(err) { // a disruption budget
		return fmt.Errorf("%w: pod %s/%s: %w", ErrNodeDrainBlocked, pod.Namespace, pod.Name, err)
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("evict pod %s/%s: %w", pod.Namespace, pod.Name, err)
	}
	return nil
}

// deleteNow deletes a pod without waiting for a kubelet that would never confirm it.
func deleteNow(ctx context.Context, client kubernetes.Interface, pod corev1.Pod) error {
	now := int64(0)
	err := client.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name,
		metav1.DeleteOptions{GracePeriodSeconds: &now, Preconditions: &metav1.Preconditions{UID: &pod.UID}})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// ForceDrainWorker empties a worker whose kubelet has stopped reporting: no
// kubelet will ever confirm an eviction there, so its pods are deleted at
// once and their controllers start them elsewhere. Pods without a controller
// and their local data go with the machine. DaemonSet pods stay until the Node
// is deleted, when Kubernetes collects them.
func ForceDrainWorker(ctx context.Context, client kubernetes.Interface, node *corev1.Node) (bool, error) {
	if err := cordon(ctx, client, node); err != nil {
		return false, err
	}
	pods, err := podsToDrain(ctx, client, node.Name)
	if err != nil || len(pods) == 0 {
		return err == nil, err
	}
	for _, pod := range pods {
		if err := deleteNow(ctx, client, pod); err != nil {
			return false, fmt.Errorf("delete pod %s/%s: %w", pod.Namespace, pod.Name, err)
		}
	}
	// A grace-0 delete usually removes the pod at once, so the stage ends in
	// this pass; a pod a finalizer keeps is still listed and looked at again.
	pods, err = podsToDrain(ctx, client, node.Name)
	return err == nil && len(pods) == 0, err
}

// exactNode reads the Node of the name, which must be the instance of the UID
// and not going; what names the read in its error.
func exactNode(ctx context.Context, client kubernetes.Interface, name string, uid types.UID, what string) (*corev1.Node, error) {
	node, err := client.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if !isInstance(node, string(uid)) {
		return nil, ErrNodeIdentityChanged
	}
	return node, nil
}

// isInstance says whether the Node is the instance of the UID and is not going.
func isInstance(node *corev1.Node, uid string) bool {
	return string(node.UID) == uid && node.DeletionTimestamp == nil
}

// mayBeInstance is isInstance for an operation that learns the UID of its Node from the one it finds: with none yet it
// may be any Node that is not going.
func mayBeInstance(node *corev1.Node, uid string) bool {
	return isInstance(node, uid) || (uid == "" && node.DeletionTimestamp == nil)
}

func nodeReady(node *corev1.Node) bool {
	return slices.ContainsFunc(node.Status.Conditions, func(condition corev1.NodeCondition) bool {
		return condition.Type == corev1.NodeReady && condition.Status == corev1.ConditionTrue
	})
}

func podReady(pod corev1.Pod) bool {
	return slices.ContainsFunc(pod.Status.Conditions, func(condition corev1.PodCondition) bool {
		return condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue
	})
}

// refuseControlPlane is why a control-plane node is neither removed nor drained.
func refuseControlPlane(node *corev1.Node) error {
	if metav1.HasLabel(node.ObjectMeta, controlPlaneLabel) {
		return fmt.Errorf("%w: control-plane node", ErrNodeDrainBlocked)
	}
	return nil
}

// cordon begins a drain. Preflight refused a control-plane node some passes ago, and a worker that takes over its
// cluster's control plane since (hack/move-control-plane.sh) is the same Node: the label is looked at again.
func cordon(ctx context.Context, client kubernetes.Interface, node *corev1.Node) error {
	if err := refuseControlPlane(node); err != nil {
		return err
	}
	if node.Spec.Unschedulable {
		return nil
	}
	node.Spec.Unschedulable = true
	if _, err := client.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("cordon node: %w", err)
	}
	return nil
}

// podsOnNode are the pods of a namespace on the node, those the label selector picks.
func podsOnNode(ctx context.Context, client kubernetes.Interface, namespace, node, labels string) ([]corev1.Pod, error) {
	pods, err := client.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{FieldSelector: "spec.nodeName=" + node, LabelSelector: labels})
	if err != nil {
		return nil, err
	}
	return pods.Items, nil
}

// podsToDrain are the node's pods a drain moves: all but DaemonSet and mirror pods.
func podsToDrain(ctx context.Context, client kubernetes.Interface, name string) ([]corev1.Pod, error) {
	pods, err := podsOnNode(ctx, client, metav1.NamespaceAll, name, "")
	if err != nil {
		return nil, fmt.Errorf("list node pods: %w", err)
	}
	return slices.DeleteFunc(pods, func(pod corev1.Pod) bool {
		owner := metav1.GetControllerOf(&pod)
		daemon := owner != nil && owner.Kind == "DaemonSet"
		mirror := metav1.HasAnnotation(pod.ObjectMeta, corev1.MirrorPodAnnotationKey)
		return daemon || mirror
	}), nil
}

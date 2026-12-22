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

// controlPlaneLabel marks a control-plane node, which is never drained.
const controlPlaneLabel = "node-role.kubernetes.io/control-plane"

// DrainWorker performs one retryable drain pass against an exact Node instance.
// It never bypasses a disruption budget or deletes a Pod directly.
func DrainWorker(ctx context.Context, client kubernetes.Interface, name string, uid types.UID) (bool, error) {
	node, err := exactNode(ctx, client, name, uid, "read node")
	if err != nil {
		return false, err
	}
	if metav1.HasLabel(node.ObjectMeta, controlPlaneLabel) {
		return false, fmt.Errorf("%w: control-plane node", ErrNodeDrainBlocked)
	}
	if err := cordon(ctx, client, node); err != nil {
		return false, err
	}
	pods, err := podsToDrain(ctx, client, name)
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
	for _, pod := range pods {
		if pod.DeletionTimestamp != nil {
			continue
		}
		if _, err := exactNode(ctx, client, name, uid, "recheck node before eviction"); err != nil {
			return false, err
		}
		eviction := &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Name: pod.Name, Namespace: pod.Namespace}, DeleteOptions: &metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &pod.UID}}}
		if err := client.PolicyV1().Evictions(pod.Namespace).Evict(ctx, eviction); apierrors.IsTooManyRequests(err) { // a disruption budget
			return false, fmt.Errorf("%w: pod %s/%s: %w", ErrNodeDrainBlocked, pod.Namespace, pod.Name, err)
		} else if err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("evict pod %s/%s: %w", pod.Namespace, pod.Name, err)
		}
	}
	return len(pods) == 0, nil
}

// ForceDrainWorker empties a worker whose kubelet has stopped reporting: no
// kubelet will ever confirm an eviction there, so its pods are deleted at
// once and their controllers start them elsewhere. Pods without a controller
// and their local data go with the machine. DaemonSet pods stay until the Node
// is deleted, when Kubernetes collects them.
func ForceDrainWorker(ctx context.Context, client kubernetes.Interface, name string, uid types.UID) (bool, error) {
	node, err := exactNode(ctx, client, name, uid, "read node")
	if err != nil {
		return false, err
	}
	if err := cordon(ctx, client, node); err != nil {
		return false, err
	}
	pods, err := podsToDrain(ctx, client, name)
	if err != nil || len(pods) == 0 {
		return err == nil, err
	}
	now := int64(0)
	for _, pod := range pods {
		err := client.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{GracePeriodSeconds: &now, Preconditions: &metav1.Preconditions{UID: &pod.UID}})
		if err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("delete pod %s/%s: %w", pod.Namespace, pod.Name, err)
		}
	}
	// A grace-0 delete usually removes the pod at once, so the stage ends in
	// this pass; a pod a finalizer keeps is still listed and looked at again.
	pods, err = podsToDrain(ctx, client, name)
	return err == nil && len(pods) == 0, err
}

// exactNode reads the Node of the name, which must be the instance of the UID
// and not going; what names the read in its error.
func exactNode(ctx context.Context, client kubernetes.Interface, name string, uid types.UID, what string) (*corev1.Node, error) {
	node, err := client.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if node.UID != uid || node.DeletionTimestamp != nil {
		return nil, ErrNodeIdentityChanged
	}
	return node, nil
}

func cordon(ctx context.Context, client kubernetes.Interface, node *corev1.Node) error {
	if node.Spec.Unschedulable {
		return nil
	}
	node.Spec.Unschedulable = true
	if _, err := client.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{}); err != nil {
		return fmt.Errorf("cordon node: %w", err)
	}
	return nil
}

// podsToDrain are the node's pods a drain moves: all but DaemonSet and mirror pods.
func podsToDrain(ctx context.Context, client kubernetes.Interface, name string) ([]corev1.Pod, error) {
	pods, err := client.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{FieldSelector: "spec.nodeName=" + name})
	if err != nil {
		return nil, fmt.Errorf("list node pods: %w", err)
	}
	return slices.DeleteFunc(pods.Items, func(pod corev1.Pod) bool {
		owner := metav1.GetControllerOf(&pod)
		daemon := owner != nil && owner.Kind == "DaemonSet"
		// The field selector again: a pod of another node must never be evicted or deleted.
		return daemon || metav1.HasAnnotation(pod.ObjectMeta, corev1.MirrorPodAnnotationKey) || pod.Spec.NodeName != name
	}), nil
}

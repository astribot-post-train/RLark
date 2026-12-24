package addon

import (
	"context"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
)

// replaceStrandedPods deletes the Addon's Pods that nothing else would replace.
func (r *pullReconciler) replaceStrandedPods(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) error {
	if err := r.replacePodsOnUnselectedNodes(ctx, mgmtAddon); err != nil {
		return err
	}
	return r.replaceOutdatedPodsWithoutImage(ctx, mgmtAddon)
}

// replaceOutdatedPodsWithoutImage deletes an OnDelete DaemonSet's Pod of an older template that runs nothing and
// cannot pull its image (the registry moved, and the node lost the image in a reboot). Such a Pod is kept for what it
// holds, csi-driver-rclone's for its node's mounts; with no container running it holds nothing, and never would start.
func (r *pullReconciler) replaceOutdatedPodsWithoutImage(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) error {
	daemonSets := &appsv1.DaemonSetList{}
	if err := r.c.LocalKubeClient.List(ctx, daemonSets, client.MatchingLabels{addons.LabelAddonName: mgmtAddon.Name}); err != nil {
		return err
	}
	for _, ds := range daemonSets.Items {
		keepsPods := ds.Spec.UpdateStrategy.Type == appsv1.OnDeleteDaemonSetStrategyType && !rollout.Rolled(&ds)
		if !keepsPods {
			continue
		}
		err := r.replacePods(ctx, ds.Namespace, ds.Spec.Selector, "replacing an outdated Pod that cannot pull its image", func(pod *corev1.Pod) (bool, error) {
			return rollout.Outdated(pod, &ds) && runsNothingWithoutImage(pod), nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// runsNothingWithoutImage: no container of pod runs, and one cannot pull its image.
func runsNothingWithoutImage(pod *corev1.Pod) bool {
	containers := slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses)
	running := slices.ContainsFunc(containers, func(s corev1.ContainerStatus) bool { return s.State.Running != nil })
	return !running && slices.ContainsFunc(containers, rollout.PullFails)
}

// replacePodsOnUnselectedNodes deletes a Pod of an Addon Deployment that runs on a node its node selector no
// longer matches, so the Deployment starts it again on a node that does. The scheduler reads the selector only
// when it places a Pod; without this, moving a label (the node a site's image cache runs on, say) would leave
// the Pod where it was. A DaemonSet's controller does this by itself.
func (r *pullReconciler) replacePodsOnUnselectedNodes(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) error {
	deployments := &appsv1.DeploymentList{}
	if err := r.c.LocalKubeClient.List(ctx, deployments, client.MatchingLabels{addons.LabelAddonName: mgmtAddon.Name}); err != nil {
		return err
	}
	for _, d := range deployments.Items {
		selector := d.Spec.Template.Spec.NodeSelector
		if len(selector) == 0 {
			continue
		}
		err := r.replacePods(ctx, d.Namespace, d.Spec.Selector, "replacing a Pod on a node its selector no longer matches", func(pod *corev1.Pod) (bool, error) {
			if pod.Spec.NodeName == "" {
				return false, nil
			}
			node := &corev1.Node{}
			err := r.c.LocalKubeClient.Get(ctx, types.NamespacedName{Name: pod.Spec.NodeName}, node)
			return !labels.SelectorFromSet(selector).Matches(labels.Set(node.Labels)), client.IgnoreNotFound(err)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// podsOf lists the Pods of a workload by its selector.
func (r *pullReconciler) podsOf(ctx context.Context, namespace string, selector *metav1.LabelSelector) ([]corev1.Pod, error) {
	pods := &corev1.PodList{}
	err := r.c.LocalKubeClient.List(ctx, pods, client.InNamespace(namespace), client.MatchingLabels(selector.MatchLabels))
	return pods.Items, err
}

// replacePods deletes the stranded Pods of a workload, those very ones, for its controller to start others; why is what
// the log says of each.
func (r *pullReconciler) replacePods(ctx context.Context, namespace string, selector *metav1.LabelSelector, why string, stranded func(*corev1.Pod) (bool, error)) error {
	pods, err := r.podsOf(ctx, namespace, selector)
	if err != nil {
		return err
	}
	for i := range pods {
		pod := &pods[i]
		if pod.DeletionTimestamp != nil {
			continue
		}
		replace, err := stranded(pod)
		if err != nil {
			return err
		}
		if !replace {
			continue
		}
		log.FromContext(ctx).Info(why, "pod", pod.Name, "node", pod.Spec.NodeName)
		if err := r.c.LocalKubeClient.Delete(ctx, pod, client.Preconditions{UID: &pod.UID}); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

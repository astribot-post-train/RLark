// Package rollout replaces the Pods of the DaemonSets RLark places.
package rollout

import (
	"context"
	"fmt"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// TemplateGenerationLabel is the label the DaemonSet controller gives each Pod: the template generation it was made
// from. The DaemonSet's own is its appsv1.DeprecatedTemplateGeneration annotation.
const TemplateGenerationLabel = "pod-template-generation"

// A node's in-use annotation is reported on a change and may be a few seconds
// behind its machine, a Pod becoming available after its minReadySeconds is no
// event, and a missed event must not leave a Pod outdated: while any is, the
// DaemonSet is looked at again this often.
const pendingInterval = 30 * time.Second

// Updater replaces the Pods of every DaemonSet RLark places (rlark.io/rollout, OnDelete): it deletes an outdated
// Pod and the DaemonSet controller starts the new one. Only Ready nodes count: the controller's own rolling update
// waits on a Pod of a node that is off, which held every other node's update; here that Pod waits for its node.
//
// Every ready node is replaced at once unless the policy names a canary (whose new Pods must be available before any
// other is touched) or a maxUnavailable bound; with whenIdle a Pod is replaced only on a node not in use.
//
// A Pod is deleted only once its node holds the new template's images: until then a pull Pod (the template's images,
// pull secrets and network, a command that does not exist) has kubelet pull them while the old Pod runs, so a node
// that reaches its registry only through the old Pod (a Station's tunnel) is not left without either.
type Updater struct {
	Local client.Client
	// Now is the clock a Pod's minReadySeconds are read against (time.Now).
	Now func() time.Time
}

// Setup reconciles such a DaemonSet when it, one of its Pods, or a node's
// readiness or in-use annotation changes.
func (u *Updater) Setup(localManager ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(localManager).
		Named("daemonset-rollout").
		For(&appsv1.DaemonSet{}, builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
			return Rolled(object.(*appsv1.DaemonSet))
		}))).
		// Its Pods and its pull Pods (owned, not controlled: the DaemonSet controller would release them).
		Watches(&corev1.Pod{}, handler.EnqueueRequestForOwner(localManager.GetScheme(), localManager.GetRESTMapper(), &appsv1.DaemonSet{})).
		Watches(&corev1.Node{}, handler.EnqueueRequestsFromMapFunc(u.daemonSets), builder.WithPredicates(predicate.Funcs{
			UpdateFunc: func(e event.UpdateEvent) bool {
				before, after := e.ObjectOld.(*corev1.Node), e.ObjectNew.(*corev1.Node)
				return Idle(before) != Idle(after) || NodeReady(before) != NodeReady(after)
			},
		})).
		Complete(u)
}

// Rolled reports whether RLark replaces daemonSet's Pods.
func Rolled(daemonSet *appsv1.DaemonSet) bool {
	_, annotated := daemonSet.Annotations[rlarkv1alpha1.RolloutAnnotation]
	return annotated && daemonSet.Spec.UpdateStrategy.Type == appsv1.OnDeleteDaemonSetStrategyType
}

// Roll makes daemonSet one whose Pods RLark replaces as policy says.
func Roll(daemonSet *appsv1.DaemonSet, policy rlarkv1alpha1.RolloutPolicy) {
	metav1.SetMetaDataAnnotation(&daemonSet.ObjectMeta, rlarkv1alpha1.RolloutAnnotation, policy.Annotation())
	daemonSet.Spec.UpdateStrategy = appsv1.DaemonSetUpdateStrategy{Type: appsv1.OnDeleteDaemonSetStrategyType}
}

// Idle reports whether node's machine says it is not in use. A node whose
// node Agent has not reported yet is not idle.
func Idle(node *corev1.Node) bool {
	value, reported := node.Annotations[rlarkv1alpha1.NodeInUseAnnotation]
	return reported && value == ""
}

func NodeReady(node *corev1.Node) bool { return NodeReadiness(node) == corev1.ConditionTrue }

// NodeReadiness is the status of node's Ready condition, "" for a node that has reported none.
func NodeReadiness(node *corev1.Node) corev1.ConditionStatus {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status
		}
	}
	return ""
}

func PodReady(pod *corev1.Pod) bool { return podReadySince(pod) != nil }

// WaitsForImage reports whether a Pod of daemonSet on a Ready node cannot pull an image. A Pod that is only starting
// (its robot was just switched on) or not ready for another reason does not count.
func WaitsForImage(ctx context.Context, reader client.Reader, daemonSet *appsv1.DaemonSet) (bool, error) {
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
		if NodeReady(&node) {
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

func (u *Updater) daemonSets(ctx context.Context, _ client.Object) []reconcile.Request {
	var list appsv1.DaemonSetList
	if err := u.Local.List(ctx, &list); err != nil {
		log.FromContext(ctx).Error(err, "list DaemonSets for a node change")
		return nil
	}
	var requests []reconcile.Request
	for i := range list.Items {
		if Rolled(&list.Items[i]) {
			requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
		}
	}
	return requests
}

// Reconcile deletes the outdated Pods of one DaemonSet that may be replaced now.
func (u *Updater) Reconcile(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	var daemonSet appsv1.DaemonSet
	if err := u.Local.Get(ctx, request.NamespacedName, &daemonSet); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err)
	}
	if !Rolled(&daemonSet) || daemonSet.DeletionTimestamp != nil {
		return reconcile.Result{}, nil
	}
	policy, err := rlarkv1alpha1.ParseRolloutPolicy(daemonSet.Annotations[rlarkv1alpha1.RolloutAnnotation])
	if err != nil {
		return reconcile.Result{}, reconcile.TerminalError(err)
	}
	// Until the DaemonSet controller has seen the current template, its Pods'
	// generation labels and its status describe the one before.
	if daemonSet.Status.ObservedGeneration < daemonSet.Generation {
		return reconcile.Result{RequeueAfter: time.Second}, nil
	}
	var pods corev1.PodList
	if err := u.Local.List(ctx, &pods, client.InNamespace(daemonSet.Namespace), client.MatchingLabels(daemonSet.Spec.Selector.MatchLabels)); err != nil {
		return reconcile.Result{}, fmt.Errorf("list the DaemonSet's Pods: %w", err)
	}
	generation := daemonSet.Annotations[appsv1.DeprecatedTemplateGeneration]
	c, err := u.census(ctx, &daemonSet, pods.Items, policy, generation)
	if err != nil {
		return reconcile.Result{}, err
	}
	pulls, err := u.pulls(ctx, &daemonSet, c.outdated > 0)
	if err != nil {
		return reconcile.Result{}, err
	}
	if c.outdated == 0 {
		return reconcile.Result{}, nil
	}
	// A node whose Pod was deleted and is not started again yet has no Pod to
	// count, but is as much on its way as one being replaced.
	if missing := int(daemonSet.Status.DesiredNumberScheduled) - c.owned; missing > 0 {
		c.inFlight += missing
	}
	replace, err := c.toReplace(policy)
	if err != nil {
		return reconcile.Result{}, reconcile.TerminalError(err)
	}
	for _, pod := range replace {
		if err := u.replace(ctx, &daemonSet, pod, c, pulls[pod.Spec.NodeName], generation); err != nil {
			return reconcile.Result{}, err
		}
	}
	return reconcile.Result{RequeueAfter: pendingInterval}, nil
}

// replace deletes an outdated Pod, and the Pod that pulled the new template's images on its node, once the node
// holds them.
func (u *Updater) replace(ctx context.Context, daemonSet *appsv1.DaemonSet, pod *corev1.Pod, c podCensus, pull *corev1.Pod, generation string) error {
	logger := log.FromContext(ctx).WithValues("daemonset", client.ObjectKeyFromObject(daemonSet))
	waiting := ""
	if pod.Spec.NodeName != "" {
		var err error
		if waiting, err = u.ensurePulled(ctx, daemonSet, c.nodes[pod.Spec.NodeName], pull); err != nil {
			return err
		}
	}
	if waiting != "" {
		logger.Info("the node does not hold the new template's images yet", "node", pod.Spec.NodeName, "pull", waiting)
		return nil
	}
	if err := u.Local.Delete(ctx, pod, client.Preconditions{UID: &pod.UID}); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete outdated Pod %s: %w", pod.Name, err)
	}
	logger.Info("replacing an outdated Pod", "pod", pod.Name, "node", pod.Spec.NodeName, "templateGeneration", generation, "updated", c.updated, "readyNodes", c.readyNodes)
	if pull == nil {
		return nil
	}
	if err := u.Local.Delete(ctx, pull); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("delete pull Pod %s: %w", pull.Name, err)
	}
	return nil
}

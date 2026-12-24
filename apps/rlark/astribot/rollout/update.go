// Package rollout replaces the Pods of the DaemonSets RLark places.
package rollout

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

// templateGenerationLabel is the label the DaemonSet controller gives each Pod:
// the template generation it was made from.
const templateGenerationLabel = "pod-template-generation"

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

func PodReady(pod *corev1.Pod) bool {
	return slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
		return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
	})
}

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

// podAvailable reports whether pod has been ready for minReadySeconds.
func podAvailable(pod *corev1.Pod, minReadySeconds int32, now time.Time) bool {
	if pod.DeletionTimestamp != nil {
		return false
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue && !condition.LastTransitionTime.Add(time.Duration(minReadySeconds)*time.Second).After(now)
		}
	}
	return false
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
		if waiting, err = u.pulled(ctx, daemonSet, c.nodes[pod.Spec.NodeName], pull); err != nil {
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

// podCensus is a DaemonSet's Pods as Reconcile counts them. Among the Pods on ready nodes: readyNodes of them in
// all, updated that run the current template and are available, inFlight that are on their way to it (being deleted,
// or new and not available yet), held that are outdated, do not run, and are on a node in use. replaceable are the
// outdated ones that run and broken those that do not, on nodes where they may be replaced now.
type podCensus struct {
	owned, readyNodes, updated, inFlight, held, outdated int
	broken, replaceable                                  []*corev1.Pod
	// nodes are the nodes of the Pods by name; nil for one that is gone.
	nodes map[string]*corev1.Node
}

func (u *Updater) census(ctx context.Context, daemonSet *appsv1.DaemonSet, pods []corev1.Pod, policy rlarkv1alpha1.RolloutPolicy, generation string) (podCensus, error) {
	c := podCensus{nodes: map[string]*corev1.Node{}}
	now := u.Now()
	for i := range pods {
		pod := &pods[i]
		if !metav1.IsControlledBy(pod, daemonSet) {
			continue
		}
		c.owned++
		old := pod.Labels[templateGenerationLabel] != generation
		if old {
			c.outdated++
		}
		// A Pod the scheduler placed on no node (its template asks more than the node has left) runs nowhere:
		// replacing an outdated one costs nothing, and there is no node to look up.
		if pod.Spec.NodeName == "" {
			if old {
				c.broken = append(c.broken, pod)
			} else {
				c.inFlight++
			}
			continue
		}
		node, found := c.nodes[pod.Spec.NodeName]
		if !found {
			node = &corev1.Node{}
			if err := u.Local.Get(ctx, types.NamespacedName{Name: pod.Spec.NodeName}, node); err != nil {
				if !apierrors.IsNotFound(err) {
					return podCensus{}, fmt.Errorf("get node %s: %w", pod.Spec.NodeName, err)
				}
				node = nil
			}
			c.nodes[pod.Spec.NodeName] = node
		}
		if node == nil || !NodeReady(node) {
			continue
		}
		c.readyNodes++
		available, mayReplace := podAvailable(pod, daemonSet.Spec.MinReadySeconds, now), !policy.WhenIdle || Idle(node)
		switch {
		case !old && available:
			c.updated++
		case !old || pod.DeletionTimestamp != nil:
			c.inFlight++
		case available:
			if mayReplace {
				c.replaceable = append(c.replaceable, pod)
			}
		case mayReplace:
			// The old template, and not running anyway.
			c.broken = append(c.broken, pod)
		default:
			c.held++
		}
	}
	return c, nil
}

// toReplace are the outdated Pods to replace now: the canary's first, then as many as the policy's bound leaves.
func (c podCensus) toReplace(policy rlarkv1alpha1.RolloutPolicy) ([]*corev1.Pod, error) {
	sort.Slice(c.replaceable, func(i, j int) bool { return c.replaceable[i].Spec.NodeName < c.replaceable[j].Spec.NodeName })
	if canary := policy.CanaryNodes(); c.updated < canary {
		// The canary is a Pod that ran: one that did not run before says
		// nothing of the new template when it does not run after.
		candidates := append(c.replaceable, c.broken...)
		return candidates[:max(0, min(canary-c.updated-c.inFlight, len(candidates)))], nil
	}
	bound, err := policy.Unavailable(c.readyNodes)
	if err != nil {
		return nil, fmt.Errorf("read maxUnavailable: %w", err)
	}
	// An outdated Pod that does not run anyway costs nothing to replace;
	// the ones that do run go within what the bound leaves.
	return append(c.broken, c.replaceable[:max(0, min(bound-c.inFlight-c.held-len(c.broken), len(c.replaceable)))]...), nil
}

// The labels of a pull Pod: the DaemonSet it pulls for and the template generation whose images it pulls.
const (
	PullForLabel      = "rlark.io/pull-for"
	pullTemplateLabel = "rlark.io/pull-template"
	// pullOnly is the pull Pod's command: no image has it, so its containers end at their start.
	pullOnly = "/rlark-pull-only"
)

// pulls are daemonSet's pull Pods for its current template by node. Those for another template, and all of them
// once nothing is outdated (keep false), are deleted.
func (u *Updater) pulls(ctx context.Context, daemonSet *appsv1.DaemonSet, keep bool) (map[string]*corev1.Pod, error) {
	var list corev1.PodList
	if err := u.Local.List(ctx, &list, client.InNamespace(daemonSet.Namespace), client.MatchingLabels{PullForLabel: daemonSet.Name}); err != nil {
		return nil, fmt.Errorf("list the pull Pods: %w", err)
	}
	pulls := map[string]*corev1.Pod{}
	for i := range list.Items {
		pull := &list.Items[i]
		if keep && pull.Labels[pullTemplateLabel] == daemonSet.Annotations[appsv1.DeprecatedTemplateGeneration] {
			pulls[pull.Spec.NodeName] = pull
			continue
		}
		if err := u.Local.Delete(ctx, pull); client.IgnoreNotFound(err) != nil {
			return nil, fmt.Errorf("delete pull Pod %s: %w", pull.Name, err)
		}
	}
	return pulls, nil
}

// templateImages are the images daemonSet's template runs, each once.
func templateImages(daemonSet *appsv1.DaemonSet) []string {
	var images []string
	for _, container := range slices.Concat(daemonSet.Spec.Template.Spec.InitContainers, daemonSet.Spec.Template.Spec.Containers) {
		if !slices.Contains(images, container.Image) {
			images = append(images, container.Image)
		}
	}
	return images
}

// holds reports whether node lists image among the ones it has (kubelet lists the largest few dozen: one it
// does not list may still be there, and its pull Pod says so at once).
func holds(node *corev1.Node, image string) bool {
	_, digest, byDigest := strings.Cut(image, "@")
	for _, held := range node.Status.Images {
		if slices.ContainsFunc(held.Names, func(name string) bool {
			return name == image || byDigest && strings.HasSuffix(name, "@"+digest)
		}) {
			return true
		}
	}
	return false
}

// pulled is "" once node holds every image of daemonSet's template, else what its pull Pod waits on; a node
// without a pull Pod gets one.
func (u *Updater) pulled(ctx context.Context, daemonSet *appsv1.DaemonSet, node *corev1.Node, pull *corev1.Pod) (string, error) {
	images := templateImages(daemonSet)
	if !slices.ContainsFunc(images, func(image string) bool { return !holds(node, image) }) {
		return "", nil
	}
	if pull == nil {
		if err := u.Local.Create(ctx, pullPod(daemonSet, node.Name, images)); client.IgnoreAlreadyExists(err) != nil {
			return "", fmt.Errorf("create the pull Pod on %s: %w", node.Name, err)
		}
		return "pull Pod made", nil
	}
	if len(pull.Status.ContainerStatuses) < len(pull.Spec.Containers) {
		// One kubelet refused (a node under disk pressure) stays Failed and has no containers. It is made anew no
		// sooner than pendingInterval: its own events bring the next look at once.
		if pull.Status.Phase == corev1.PodFailed && u.Now().Sub(pull.CreationTimestamp.Time) >= pendingInterval {
			if err := u.Local.Delete(ctx, pull); client.IgnoreNotFound(err) != nil {
				return "", fmt.Errorf("delete refused pull Pod %s: %w", pull.Name, err)
			}
		}
		if pull.Status.Reason != "" {
			return fmt.Sprintf("pull Pod %s: %s %s", pull.Status.Phase, pull.Status.Reason, pull.Status.Message), nil
		}
		return fmt.Sprintf("pull Pod %s", pull.Status.Phase), nil
	}
	var waiting []string
	for _, status := range pull.Status.ContainerStatuses {
		// A container that ran or ended was made from its image: the image is on the node.
		if status.State.Waiting != nil {
			waiting = append(waiting, fmt.Sprintf("%s %s %s", status.Image, status.State.Waiting.Reason, status.State.Waiting.Message))
		}
	}
	return strings.Join(waiting, "; "), nil
}

// pullPod is a Pod on node that has kubelet pull images as daemonSet's Pods pull them, and runs nothing.
func pullPod(daemonSet *appsv1.DaemonSet, node string, images []string) *corev1.Pod {
	template, generation := daemonSet.Spec.Template.Spec, daemonSet.Annotations[appsv1.DeprecatedTemplateGeneration]
	containers := make([]corev1.Container, 0, len(images))
	for i, image := range images {
		containers = append(containers, corev1.Container{Name: fmt.Sprintf("image-%d", i), Image: image, ImagePullPolicy: corev1.PullIfNotPresent, Command: []string{pullOnly}})
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: daemonSet.Name + "-pull" + generation + "-" + node, Namespace: daemonSet.Namespace,
			Labels:          map[string]string{PullForLabel: daemonSet.Name, pullTemplateLabel: generation},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "DaemonSet", Name: daemonSet.Name, UID: daemonSet.UID}},
		},
		Spec: corev1.PodSpec{
			NodeName: node, RestartPolicy: corev1.RestartPolicyNever, HostNetwork: template.HostNetwork,
			ImagePullSecrets: template.ImagePullSecrets, Tolerations: []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
			AutomountServiceAccountToken: new(false), TerminationGracePeriodSeconds: new(int64(0)), Containers: containers,
		},
	}
}

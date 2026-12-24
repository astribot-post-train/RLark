package rollout

import (
	"context"
	"fmt"
	"sort"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// podState is where a Pod is on the way to its DaemonSet's current template.
type podState int

const (
	// podUpdated runs the current template and is available.
	podUpdated podState = iota
	// podInFlight is on its way there: being deleted, or new and not available yet.
	podInFlight
	// podReplaceable is outdated and runs, on a node where it may be replaced now; podRunsInUse on one in use.
	podReplaceable
	podRunsInUse
	// podBroken is outdated and does not run, on a node where it may be replaced now; podBrokenInUse on one in use.
	podBroken
	podBrokenInUse
)

// stateOf is a Pod's state on its node, a Ready one. A Pod the scheduler placed on no node (node is nil: its template
// asks more than the node has left) runs nowhere, and replacing an outdated one costs nothing.
func stateOf(pod *corev1.Pod, node *corev1.Node, outdated, available, whenIdle bool) podState {
	if node == nil {
		if outdated {
			return podBroken
		}
		return podInFlight
	}
	mayReplace := !whenIdle || Idle(node)
	switch {
	case !outdated && available:
		return podUpdated
	case !outdated || pod.DeletionTimestamp != nil:
		return podInFlight
	case available && mayReplace:
		return podReplaceable
	case available:
		return podRunsInUse
	case mayReplace:
		return podBroken
	}
	return podBrokenInUse
}

// podCensus is a DaemonSet's Pods as Reconcile counts them. A Pod on a node that is not Ready is only owned and, where
// it is, outdated; the others count by their podState too, held being those podBrokenInUse.
type podCensus struct {
	owned, outdated, readyNodes int
	updated, inFlight, held     int
	broken, replaceable         []*corev1.Pod
	// nodes are the nodes of the Pods by name; nil for one that is gone.
	nodes map[string]*corev1.Node
}

// census counts the Pods daemonSet controls; generation is that of its current template.
func (u *Updater) census(ctx context.Context, daemonSet *appsv1.DaemonSet, pods []corev1.Pod, policy rlarkv1alpha1.RolloutPolicy, generation string) (podCensus, error) {
	c := podCensus{nodes: map[string]*corev1.Node{}}
	now := u.Now()
	for i := range pods {
		pod := &pods[i]
		if !metav1.IsControlledBy(pod, daemonSet) {
			continue
		}
		c.owned++
		outdated := pod.Labels[TemplateGenerationLabel] != generation
		if outdated {
			c.outdated++
		}
		var node *corev1.Node
		if pod.Spec.NodeName != "" {
			var err error
			if node, err = u.nodeOf(ctx, pod, c.nodes); err != nil {
				return podCensus{}, err
			}
			if node == nil || !NodeReady(node) {
				continue
			}
			c.readyNodes++
		}
		c.add(pod, stateOf(pod, node, outdated, podAvailable(pod, daemonSet.Spec.MinReadySeconds, now), policy.WhenIdle))
	}
	return c, nil
}

func (c *podCensus) add(pod *corev1.Pod, state podState) {
	switch state {
	case podUpdated:
		c.updated++
	case podInFlight:
		c.inFlight++
	case podReplaceable:
		c.replaceable = append(c.replaceable, pod)
	case podBroken:
		c.broken = append(c.broken, pod)
	case podBrokenInUse:
		c.held++
	case podRunsInUse:
		// It keeps running and takes nothing of what the policy lets be unavailable.
	}
}

// nodeOf is the Pod's node, nil for one that is gone, kept in nodes by its name.
func (u *Updater) nodeOf(ctx context.Context, pod *corev1.Pod, nodes map[string]*corev1.Node) (*corev1.Node, error) {
	name := pod.Spec.NodeName
	if node, read := nodes[name]; read {
		return node, nil
	}
	node := &corev1.Node{}
	err := u.Local.Get(ctx, types.NamespacedName{Name: name}, node)
	if apierrors.IsNotFound(err) {
		node = nil
	} else if err != nil {
		return nil, fmt.Errorf("get node %s: %w", name, err)
	}
	nodes[name] = node
	return node, nil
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
	left := bound - c.inFlight - c.held - len(c.broken)
	return append(c.broken, c.replaceable[:max(0, min(left, len(c.replaceable)))]...), nil
}

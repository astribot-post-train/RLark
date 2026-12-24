package addon

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
)

// NotReadyMessageAnnotation on an Addon workload names, in the operator's words, what it means when the
// workload is not ready ("site cache unavailable"); the Addon's status message starts with it.
const NotReadyMessageAnnotation = "rlark.io/not-ready-message"

// deploymentNotReady is empty for a Deployment whose Pods are all of its current template and ready (Pods of an
// older template, a rollout stuck on an image pull, say, do not count); otherwise it says what is missing.
func (r *pullReconciler) deploymentNotReady(ctx context.Context, d *appsv1.Deployment) string {
	status, wanted := d.Status, *d.Spec.Replicas
	observed := status.ObservedGeneration >= d.Generation
	allUpdated := status.UpdatedReplicas >= wanted && status.Replicas <= status.UpdatedReplicas
	if observed && allUpdated && status.ReadyReplicas >= wanted {
		return ""
	}
	msg := fmt.Sprintf("Deployment %s: %d/%d updated, %d ready", d.Name, status.UpdatedReplicas, wanted, status.ReadyReplicas)
	if why := r.podState(ctx, d.Namespace, d.Spec.Selector); why != "" {
		msg += "; " + why
	}
	if label := d.Annotations[NotReadyMessageAnnotation]; label != "" {
		msg = label + ": " + msg
	}
	return msg
}

// statefulSetNotReady is empty for a StatefulSet whose Pods are all of its current template and ready.
func statefulSetNotReady(ss *appsv1.StatefulSet) string {
	observed := ss.Status.ObservedGeneration >= ss.Generation
	if observed && min(ss.Status.UpdatedReplicas, ss.Status.ReadyReplicas) >= *ss.Spec.Replicas {
		return ""
	}
	return fmt.Sprintf("StatefulSet %s: %d/%d ready", ss.Name, ss.Status.ReadyReplicas, *ss.Spec.Replicas)
}

// daemonSetNotReady is empty for a DaemonSet that is as far as it was asked to be; otherwise it says what it
// waits for.
func (r *pullReconciler) daemonSetNotReady(ctx context.Context, ds *appsv1.DaemonSet) (string, error) {
	status := ds.Status
	if status.ObservedGeneration < ds.Generation {
		return fmt.Sprintf("DaemonSet %s: not yet observed", ds.Name), nil
	}
	// A DaemonSet meant for one class of nodes (a robot's, say) is fine on a
	// cluster without such nodes; one meant for every node is not.
	pod := ds.Spec.Template.Spec
	forEveryNode := len(pod.NodeSelector) == 0 && (pod.Affinity == nil || pod.Affinity.NodeAffinity == nil)
	if status.DesiredNumberScheduled == 0 && forEveryNode {
		return fmt.Sprintf("DaemonSet %s: no nodes scheduled", ds.Name), nil
	}
	if rollout.Rolled(ds) {
		return r.rolledNotReady(ctx, ds)
	}
	// Under OnDelete the Pods take a new template only when someone replaces them (csi-driver-rclone keeps
	// a node's mounts that way), so not-yet-updated Pods are what was asked for, not an unfinished rollout.
	keepsPods := ds.Spec.UpdateStrategy.Type == appsv1.OnDeleteDaemonSetStrategyType
	allUpdated := keepsPods || status.UpdatedNumberScheduled >= status.DesiredNumberScheduled
	if allUpdated && status.NumberReady >= status.DesiredNumberScheduled {
		return "", nil
	}
	message := fmt.Sprintf("DaemonSet %s: %d/%d ready", ds.Name, status.NumberReady, status.DesiredNumberScheduled)
	waiting, err := r.notReadyPods(ctx, ds)
	if err != nil {
		return "", err
	}
	if len(waiting) > 0 {
		message += "; waiting on " + strings.Join(waiting, ", ")
	}
	return message, nil
}

// rolledNotReady is daemonSetNotReady for a DaemonSet RLark rolls.
func (r *pullReconciler) rolledNotReady(ctx context.Context, ds *appsv1.DaemonSet) (string, error) {
	policy, err := rlarkv1alpha1.ParseRolloutPolicy(ds.Annotations[rlarkv1alpha1.RolloutAnnotation])
	if err != nil {
		return "", err
	}
	waiting, err := r.rolloutWaitsOn(ctx, ds, policy)
	if err != nil {
		return "", err
	}
	if missing := ds.Status.DesiredNumberScheduled - ds.Status.CurrentNumberScheduled; missing > 0 {
		waiting = append(waiting, fmt.Sprintf("%d node(s) without a Pod", missing))
	}
	if len(waiting) == 0 {
		return "", nil
	}
	return fmt.Sprintf("DaemonSet %s: waiting on %s", ds.Name, strings.Join(waiting, ", ")), nil
}

// podState says why a workload is not ready, from its first not-ready Pod that tells. Empty when nothing more specific
// is known.
func (r *pullReconciler) podState(ctx context.Context, namespace string, selector *metav1.LabelSelector) string {
	pods, _ := r.podsOf(ctx, namespace, selector)
	for i := range pods {
		if rollout.PodReady(&pods[i]) {
			continue
		}
		if why := r.whyNotReady(ctx, &pods[i]); why != "" {
			return why
		}
	}
	return ""
}

// whyNotReady is the init container still running and the last line it logged (a prewarm reports its progress there), a
// container waiting on an image pull or a crash, or the scheduler's reason.
func (r *pullReconciler) whyNotReady(ctx context.Context, pod *corev1.Pod) string {
	for _, s := range pod.Status.InitContainerStatuses {
		if s.State.Running != nil {
			return fmt.Sprintf("init container %s running since %s: %s", s.Name, s.State.Running.StartedAt.Format("15:04:05"), r.lastLogLine(ctx, pod, s.Name))
		}
		if s.State.Waiting != nil {
			return fmt.Sprintf("init container %s %s: %s", s.Name, s.State.Waiting.Reason, s.State.Waiting.Message)
		}
	}
	for _, s := range pod.Status.ContainerStatuses {
		if s.State.Waiting != nil {
			return fmt.Sprintf("container %s %s: %s", s.Name, s.State.Waiting.Reason, s.State.Waiting.Message)
		}
	}
	return notScheduled(pod)
}

func (r *pullReconciler) lastLogLine(ctx context.Context, pod *corev1.Pod, container string) string {
	tail := int64(1)
	raw, err := r.logs.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{Container: container, TailLines: &tail}).DoRaw(ctx)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// notReadyPods names, sorted, the nodes on which a DaemonSet's Pod is not ready and why.
func (r *pullReconciler) notReadyPods(ctx context.Context, ds *appsv1.DaemonSet) ([]string, error) {
	notReady := func(pod *corev1.Pod) bool { return !rollout.PodReady(pod) }
	return r.waitingPods(ctx, ds, notReady, func(pod *corev1.Pod) (string, error) {
		node := &corev1.Node{}
		err := r.c.LocalKubeClient.Get(ctx, client.ObjectKey{Name: pod.Spec.NodeName}, node)
		if apierrors.IsNotFound(err) {
			return onNode(pod, "node not found"), nil
		}
		if err != nil {
			return onNode(pod, "node not read: "+err.Error()), nil
		}
		return onNode(pod, podWaitReason(pod, node)), nil
	})
}

// rolloutWaitsOn names, sorted, what a DaemonSet RLark rolls waits for: only Ready nodes, for a Pod that is not
// ready, or for one of the old template once its node is idle if the policy asks for that.
func (r *pullReconciler) rolloutWaitsOn(ctx context.Context, ds *appsv1.DaemonSet, policy rlarkv1alpha1.RolloutPolicy) ([]string, error) {
	unfinished := func(pod *corev1.Pod) bool { return !rollout.PodReady(pod) || rollout.Outdated(pod, ds) }
	return r.waitingPods(ctx, ds, unfinished, func(pod *corev1.Pod) (string, error) {
		node := &corev1.Node{}
		if err := r.c.LocalKubeClient.Get(ctx, client.ObjectKey{Name: pod.Spec.NodeName}, node); client.IgnoreNotFound(err) != nil {
			return "", err
		}
		switch {
		case !rlarkv1alpha1.KubernetesNodeReady(node):
			// A node that is off is not waited on, nor one that is gone, which has no Ready condition.
			return "", nil
		case !rollout.PodReady(pod):
			return onNode(pod, podWaitReason(pod, node)), nil
		case policy.WhenIdle && !rollout.Idle(node):
			return "", nil
		}
		return onNode(pod, "to be updated"), nil
	})
}

// waitingPods names, sorted, a DaemonSet's unfinished Pods as describe does; one it returns nothing for is left out.
// A Pod the scheduler placed on no node is named itself.
func (r *pullReconciler) waitingPods(ctx context.Context, ds *appsv1.DaemonSet, unfinished func(*corev1.Pod) bool, describe func(*corev1.Pod) (string, error)) ([]string, error) {
	pods, err := r.podsOf(ctx, ds.Namespace, ds.Spec.Selector)
	if err != nil {
		return nil, err
	}
	var waiting []string
	for i := range pods {
		pod := &pods[i]
		if !unfinished(pod) {
			continue
		}
		if pod.Spec.NodeName == "" {
			waiting = append(waiting, fmt.Sprintf("Pod %s (%s)", pod.Name, notScheduled(pod)))
			continue
		}
		description, err := describe(pod)
		if err != nil {
			return nil, err
		}
		if description != "" {
			waiting = append(waiting, description)
		}
	}
	sort.Strings(waiting)
	return waiting, nil
}

func onNode(pod *corev1.Pod, reason string) string {
	return fmt.Sprintf("%s (%s)", pod.Spec.NodeName, reason)
}

// notScheduled is the scheduler's reason for a Pod it placed on no node.
func notScheduled(pod *corev1.Pod) string {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			return "not scheduled: " + c.Message
		}
	}
	return ""
}

func podWaitReason(pod *corev1.Pod, node *corev1.Node) string {
	if !rlarkv1alpha1.KubernetesNodeReady(node) {
		return "node NotReady"
	}
	// Init containers first: while one is stuck, the others say only PodInitializing.
	for _, status := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		if status.State.Waiting != nil {
			return status.State.Waiting.Reason
		}
	}
	return string(pod.Status.Phase)
}

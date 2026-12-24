package rollout

import (
	"context"
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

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

// ensurePulled is "" once node holds every image of daemonSet's template, else what its pull Pod waits on. It makes
// the pull Pod of a node without one, and deletes one that kubelet refused so that the next look makes it anew.
func (u *Updater) ensurePulled(ctx context.Context, daemonSet *appsv1.DaemonSet, node *corev1.Node, pull *corev1.Pod) (string, error) {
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
		age := u.Now().Sub(pull.CreationTimestamp.Time)
		if pull.Status.Phase == corev1.PodFailed && age >= pendingInterval {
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

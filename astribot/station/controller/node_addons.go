package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// addonNameLabel is LabelAddonName of apps/rlark/pkg/addons: the cluster
// agent puts it on every object an Addon renders, its DaemonSets among them.
// An Addon's pods carry what its own manifests give them, so they are found
// through the DaemonSet's selector.
const addonNameLabel = "rlark.io/addon-name"

// addonsReady says whether every Addon the class names has a ready pod of
// one of its DaemonSets on the node.
func (d *InstallerJoinDriver) addonsReady(ctx context.Context, op *stationv1alpha1.NodeOperation, addons []string) (bool, error) {
	if len(addons) == 0 {
		return true, nil
	}
	member, err := memberClient(ctx, d.Members, op)
	if err != nil {
		return false, err
	}
	for _, addon := range addons {
		sets, err := member.AppsV1().DaemonSets(metav1.NamespaceAll).List(ctx, metav1.ListOptions{LabelSelector: addonNameLabel + "=" + addon})
		if err != nil {
			return false, fmt.Errorf("list the DaemonSets of Addon %s: %w", addon, err)
		}
		ready := false
		for _, set := range sets.Items {
			setReady, err := readyOn(ctx, member, set, op.Spec.NodeName)
			if err != nil {
				return false, fmt.Errorf("list the pods of Addon %s: %w", addon, err)
			}
			ready = ready || setReady
		}
		if !ready {
			return false, nil
		}
	}
	return true, nil
}

// readyOn says whether the DaemonSet has a ready pod on the node.
func readyOn(ctx context.Context, member kubernetes.Interface, set appsv1.DaemonSet, nodeName string) (bool, error) {
	pods, err := member.CoreV1().Pods(set.Namespace).List(ctx, metav1.ListOptions{
		LabelSelector: metav1.FormatLabelSelector(set.Spec.Selector),
		FieldSelector: "spec.nodeName=" + nodeName,
	})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(pods.Items, func(pod corev1.Pod) bool {
		// The field selector again: not every API in front of a cluster filters by it.
		return pod.Spec.NodeName == nodeName && pod.DeletionTimestamp == nil && podReady(pod)
	}), nil
}

func podReady(pod corev1.Pod) bool {
	return slices.ContainsFunc(pod.Status.Conditions, func(condition corev1.PodCondition) bool {
		return condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue
	})
}

// published reads a file an addon publishes, in the first of the directories that holds it.
func (d *InstallerJoinDriver) published(addon, name string) ([]byte, error) {
	for _, directory := range d.AddonsDirs {
		root, err := os.OpenRoot(directory)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		data, err := root.ReadFile(filepath.Join(addon, name))
		_ = root.Close()
		if !errors.Is(err, os.ErrNotExist) {
			return data, err
		}
	}
	return nil, os.ErrNotExist
}

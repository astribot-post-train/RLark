package addon

import (
	"context"
	"errors"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	nodev1 "k8s.io/api/node/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
)

// errAddonCleanupPending: deletions were asked for. The cleanup is done once a pass finds nothing.
var errAddonCleanupPending = errors.New("addon resource deletion pending")

// ownedResourceLists are the kinds an Addon's manifests create, listed by its labels to clean up or prune them.
func ownedResourceLists() []client.ObjectList {
	return []client.ObjectList{
		&appsv1.DeploymentList{}, &appsv1.DaemonSetList{}, &appsv1.StatefulSetList{},
		&corev1.ConfigMapList{}, &corev1.ServiceList{}, &corev1.SecretList{},
		&rbacv1.ClusterRoleBindingList{}, &rbacv1.ClusterRoleList{}, &rbacv1.RoleBindingList{}, &rbacv1.RoleList{},
		&corev1.ServiceAccountList{}, &storagev1.CSIDriverList{}, &storagev1.StorageClassList{},
		&nodev1.RuntimeClassList{},
	}
}

// deleteOwned deletes the Addon's objects that are unwanted and reports whether it asked for any deletion. An
// object is deleted as it was listed: one relabelled or replaced since is not.
func (r *pullReconciler) deleteOwned(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon, unwanted func(client.Object) bool) (bool, error) {
	owned := client.MatchingLabels{addons.LabelAddonName: mgmtAddon.Name, addons.LabelAddonUID: string(mgmtAddon.UID)}
	deleting := false
	for _, list := range ownedResourceLists() {
		if err := r.c.LocalKubeClient.List(ctx, list, owned); err != nil {
			return false, fmt.Errorf("list addon resources %T: %w", list, err)
		}
		for _, item := range extractItems(list) {
			if !unwanted(item) {
				continue
			}
			uid, version := item.GetUID(), item.GetResourceVersion()
			err := r.c.LocalKubeClient.Delete(ctx, item, client.Preconditions{UID: &uid, ResourceVersion: &version})
			if client.IgnoreNotFound(err) != nil {
				return false, fmt.Errorf("delete addon resource %s/%s: %w", item.GetNamespace(), item.GetName(), err)
			}
			deleting = deleting || err == nil
		}
	}
	return deleting, nil
}

// clearLeftovers takes away what earlier revisions left once this one is applied: the objects it no longer renders,
// then the Pods that cannot follow their workload by themselves. The error is the Addon's status message.
func (r *pullReconciler) clearLeftovers(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) error {
	if err := r.pruneUnrendered(ctx, mgmtAddon); err != nil {
		return err
	}
	if err := r.replaceStrandedPods(ctx, mgmtAddon); err != nil {
		return fmt.Errorf("placement: %w", err)
	}
	return nil
}

// pruneUnrendered deletes the Addon's objects this revision no longer renders (a value that turns a part off, as
// site-registry's empty prewarm does). Every object an apply pass renders carries the revision's generation, created
// with it or updated to it, so an owned object with another generation is not rendered any more.
func (r *pullReconciler) pruneUnrendered(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) error {
	_, err := r.deleteOwned(ctx, mgmtAddon, func(item client.Object) bool {
		return item.GetAnnotations()[AddonGenerationAnnotation] != addonGeneration(mgmtAddon)
	})
	return err
}

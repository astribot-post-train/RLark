package addon

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
)

// AddonGenerationAnnotation records the Addon generation a local resource was rendered from. Not its
// resourceVersion: every status write moves that, so the Addon would never read as ready.
const AddonGenerationAnnotation = "rlark.io/addon-generation"

func addonGeneration(mgmtAddon *rlarkv1alpha1.Addon) string {
	return strconv.FormatInt(mgmtAddon.Generation, 10)
}

var errPackageMissing = errors.New("PackageMissing")

// renderedPrefix names the Secret that keeps an Addon's rendering in the cluster.
const renderedPrefix = "addon-rendered-"

// rendered returns the Addon's manifests for its current generation, rendered once from its published Package
// and kept in a Secret, so its workloads change when the Addon does and not when a newer agent would render it
// differently. A generation whose Package is not there is errPackageMissing.
func (r *pullReconciler) rendered(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) ([]addons.Manifest, error) {
	generation := addonGeneration(mgmtAddon)
	kept := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: renderedPrefix + mgmtAddon.Name, Namespace: apis.Namespace}}
	err := r.c.LocalKubeClient.Get(ctx, client.ObjectKeyFromObject(kept), kept)
	if client.IgnoreNotFound(err) != nil {
		return nil, fmt.Errorf("get the kept rendering: %w", err)
	}
	exists := err == nil
	if exists && kept.Labels[addons.LabelAddonUID] == string(mgmtAddon.UID) && kept.Annotations[AddonGenerationAnnotation] == generation {
		names := slices.Sorted(maps.Keys(kept.Data))
		manifests := make([]addons.Manifest, 0, len(names))
		for _, name := range names {
			manifests = append(manifests, addons.Manifest{Raw: kept.Data[name]})
		}
		return manifests, nil
	}

	manifests, err := r.renderPackage(ctx, mgmtAddon)
	if err != nil {
		return nil, err
	}
	kept.Labels = map[string]string{addons.LabelAddonName: mgmtAddon.Name, addons.LabelAddonUID: string(mgmtAddon.UID)}
	kept.Annotations = map[string]string{AddonGenerationAnnotation: generation}
	kept.Data = map[string][]byte{}
	for i, manifest := range manifests {
		kept.Data[fmt.Sprintf("%03d.yaml", i)] = manifest.Raw
	}
	if exists {
		err = r.c.LocalKubeClient.Update(ctx, kept)
	} else {
		err = r.c.LocalKubeClient.Create(ctx, kept)
	}
	if err != nil {
		return nil, fmt.Errorf("keep the rendering: %w", err)
	}
	return manifests, nil
}

// renderPackage renders the Addon from the Package published to its cluster.
func (r *pullReconciler) renderPackage(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon) ([]addons.Manifest, error) {
	published := &corev1.ConfigMap{}
	name := addons.PackageName(mgmtAddon.Spec.AddonName, mgmtAddon.Spec.Version)
	if err := r.c.ManagementClient.Get(ctx, client.ObjectKey{Namespace: mgmtAddon.Namespace, Name: name}, published); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return nil, fmt.Errorf("%w: version %q of addon %q has not been published to this cluster (%s); install or update the Addon through the Gateway, which publishes it", errPackageMissing, mgmtAddon.Spec.Version, mgmtAddon.Spec.AddonName, name)
		}
		return nil, fmt.Errorf("get package %s: %w", name, err)
	}
	item, err := addons.FromPackage(published.Data)
	if err != nil {
		return nil, fmt.Errorf("package %s: %w", name, err)
	}
	return item.Render(mgmtAddon.Spec.Values, apis.Namespace, mgmtAddon.Name, string(mgmtAddon.UID))
}

// packageMissing reports a revision whose Package is not there. Nothing of the Addon is touched. Where nothing
// new was asked of it (the agent was replaced, the Addon is as it was), its workloads are still what its status
// says; a new revision that cannot be rendered has failed.
func (r *pullReconciler) packageMissing(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon, missing error) (reconcile.Result, error) {
	phase := mgmtAddon.Status.Phase
	if phase == "" || mgmtAddon.Status.ObservedGeneration != mgmtAddon.Generation {
		phase = rlarkv1alpha1.AddonPhaseFailed
	}
	r.updateStatus(ctx, mgmtAddon, phase, missing.Error())
	return reconcile.Result{RequeueAfter: AddonRequeueInterval}, nil
}

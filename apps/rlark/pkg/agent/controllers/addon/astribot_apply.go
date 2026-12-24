package addon

import (
	"context"
	"encoding/base64"
	"fmt"
	"reflect"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	raykubernetes "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
)

// applyManifests applies what was rendered of the Addon and then clears what it no longer has. The error is the Addon's
// status message.
func (r *pullReconciler) applyManifests(ctx context.Context, mgmtAddon *rlarkv1alpha1.Addon, manifests []addons.Manifest) error {
	var storageViews []storageref.View
	for i, manifest := range manifests {
		objects, err := parseManifest(manifest.Raw)
		if err != nil {
			return fmt.Errorf("parse manifest %d: %w", i, err)
		}
		for _, object := range objects {
			if err := r.resolveStorage(ctx, object, mgmtAddon.Namespace, &storageViews); err != nil {
				return fmt.Errorf("storage: %w", err)
			}
			if err := rollDaemonSet(object); err != nil {
				return fmt.Errorf("%s/%s: %w", object.GetKind(), object.GetName(), err)
			}
			injectLabels(object, mgmtAddon.Name, string(mgmtAddon.UID))
			object.SetAnnotations(mergeMaps(object.GetAnnotations(), map[string]string{AddonGenerationAnnotation: addonGeneration(mgmtAddon)}))
			if err := r.applyObject(ctx, object, mgmtAddon); err != nil {
				return fmt.Errorf("apply %s/%s: %w", object.GetKind(), object.GetName(), err)
			}
		}
	}
	return r.clearLeftovers(ctx, mgmtAddon)
}

// rollDaemonSet hands an Addon's DaemonSet to RLark's rollout (package rollout) so a node that is off does not
// hold the others back. The policy is the rlark.io/rollout annotation, else the template's maxUnavailable; an
// OnDelete template without the annotation keeps its Pods (csi-driver-rclone keeps a node's mounts that way).
func rollDaemonSet(obj *unstructured.Unstructured) error {
	if obj.GroupVersionKind() != appsv1.SchemeGroupVersion.WithKind("DaemonSet") {
		return nil
	}
	annotation, annotated := obj.GetAnnotations()[rlarkv1alpha1.RolloutAnnotation]
	strategy, _, _ := unstructured.NestedString(obj.Object, "spec", "updateStrategy", "type")
	keepsPods := strategy == string(appsv1.OnDeleteDaemonSetStrategyType) && !annotated
	if keepsPods {
		return nil
	}
	policy := rlarkv1alpha1.RolloutPolicy{}
	if annotated {
		var err error
		if policy, err = rlarkv1alpha1.ParseRolloutPolicy(annotation); err != nil {
			return err
		}
	}
	if policy.MaxUnavailable == nil {
		policy.MaxUnavailable = templateMaxUnavailable(obj)
	}
	obj.SetAnnotations(mergeMaps(obj.GetAnnotations(), map[string]string{rlarkv1alpha1.RolloutAnnotation: policy.Annotation()}))
	return unstructured.SetNestedMap(obj.Object, map[string]interface{}{"type": string(appsv1.OnDeleteDaemonSetStrategyType)}, "spec", "updateStrategy")
}

// templateMaxUnavailable is the bound an Addon's DaemonSet template writes for its rolling update, nil when it writes none.
func templateMaxUnavailable(obj *unstructured.Unstructured) *intstr.IntOrString {
	written, found, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec", "updateStrategy", "rollingUpdate", "maxUnavailable")
	if !found {
		return nil
	}
	bound := intstr.Parse(fmt.Sprint(written))
	return &bound
}

// injectImagePullSecrets gives the Pods of an Addon workload the image registry
// credentials distributed to this cluster, matched by image name exactly as for
// a Task's Pods, so an Addon needs no pull-secret parameter of its own.
func (r *pullReconciler) injectImagePullSecrets(ctx context.Context, obj *unstructured.Unstructured) error {
	raw, found, err := unstructured.NestedMap(obj.Object, "spec", "template")
	if err != nil || !found {
		return err
	}
	template := &corev1.PodTemplateSpec{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, template); err != nil {
		return fmt.Errorf("%s/%s pod template: %w", obj.GetKind(), obj.GetName(), err)
	}
	before := len(template.Spec.ImagePullSecrets)
	if err := raykubernetes.EnsureImagePullSecrets(ctx, r.c.LocalKubeClient, template, obj.GetNamespace()); err != nil {
		return err
	}
	if len(template.Spec.ImagePullSecrets) == before {
		return nil
	}
	secrets := make([]interface{}, 0, len(template.Spec.ImagePullSecrets))
	for _, secret := range template.Spec.ImagePullSecrets {
		secrets = append(secrets, map[string]interface{}{"name": secret.Name})
	}
	return unstructured.SetNestedSlice(obj.Object, secrets, "spec", "template", "spec", "imagePullSecrets")
}

// alreadyApplied says whether existing needs no update: applied from this Addon revision with the specified
// fields still as rendered (the revision annotation alone does not prove that). Another instance's object is
// never adopted.
//
// The image pull credentials given by image name are not a reason to replace the running Pods of an Addon that has
// not changed (a credential that comes to match, or is deleted): obj keeps the live ones, and takes the current ones
// with the Addon's next change, or at once while a Pod may be waiting for the very credential.
func (r *pullReconciler) alreadyApplied(ctx context.Context, obj, existing *unstructured.Unstructured, mgmtAddon *rlarkv1alpha1.Addon) (bool, error) {
	owner := existing.GetLabels()
	if owner[addons.LabelAddonName] != mgmtAddon.Name || owner[addons.LabelAddonUID] != string(mgmtAddon.UID) {
		return false, fmt.Errorf("ownership conflict for %s/%s", obj.GetKind(), client.ObjectKeyFromObject(obj))
	}
	if existing.GetAnnotations()[AddonGenerationAnnotation] != addonGeneration(mgmtAddon) {
		return false, nil
	}
	waits, err := r.mayWaitForImage(ctx, existing)
	if err != nil {
		return false, err
	}
	if !waits {
		keepLivePullSecrets(obj, existing)
	}
	return desiredFieldsMatch(obj, existing), nil
}

// mayWaitForImage is rollout.MayWaitForImage for an object as the cluster has it.
func (r *pullReconciler) mayWaitForImage(ctx context.Context, object *unstructured.Unstructured) (bool, error) {
	if object.GroupVersionKind().Group != appsv1.GroupName {
		return false, nil
	}
	workload, err := r.c.LocalKubeClient.Scheme().New(object.GroupVersionKind())
	if err != nil {
		return false, err
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, workload); err != nil {
		return false, fmt.Errorf("read %s %s: %w", object.GetKind(), object.GetName(), err)
	}
	return rollout.MayWaitForImage(ctx, r.c.LocalKubeClient, workload.(client.Object))
}

// keepLivePullSecrets gives obj's Pod template the image pull credentials it has in existing.
func keepLivePullSecrets(obj, existing *unstructured.Unstructured) {
	path := []string{"spec", "template", "spec", "imagePullSecrets"}
	if live, found, _ := unstructured.NestedFieldCopy(existing.Object, path...); found {
		_ = unstructured.SetNestedField(obj.Object, live, path...)
	} else {
		unstructured.RemoveNestedField(obj.Object, path...)
	}
}

// desiredFieldsMatch ignores server-defaulted fields absent from the rendered
// object, while detecting changes to fields the Addon explicitly specifies.
func desiredFieldsMatch(desired, existing *unstructured.Unstructured) bool {
	// Kubernetes consumes Secret.stringData on write and returns only base64 data on read: compare what it becomes.
	if stringData, found, _ := unstructured.NestedStringMap(desired.Object, "stringData"); found && desired.GetKind() == "Secret" {
		desired = desired.DeepCopy()
		delete(desired.Object, "stringData")
		for key, value := range stringData {
			_ = unstructured.SetNestedField(desired.Object, base64.StdEncoding.EncodeToString([]byte(value)), "data", key)
		}
	}
	for k, v := range desired.Object {
		switch k {
		case "apiVersion", "kind", "metadata", "status":
			continue
		}
		if !desiredValueMatches(v, existing.Object[k]) {
			return false
		}
	}
	return true
}

func desiredValueMatches(want, got interface{}) bool {
	switch w := want.(type) {
	case map[string]interface{}:
		g, ok := got.(map[string]interface{})
		if !ok {
			return false
		}
		for k, value := range w {
			actual, exists := g[k]
			if !exists || !desiredValueMatches(value, actual) {
				return false
			}
		}
		return true
	case []interface{}:
		g, ok := got.([]interface{})
		if !ok || len(w) != len(g) {
			return false
		}
		for i := range w {
			if !desiredValueMatches(w[i], g[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(want, got)
	}
}

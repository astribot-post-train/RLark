package addon

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	nodev1 "k8s.io/api/node/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	raykubernetes "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
)

const (
	// AddonGenerationAnnotation records the Addon generation a local resource was rendered from. Not its
	// resourceVersion: every status write moves that, so the Addon would never read as ready.
	AddonGenerationAnnotation = "rlark.io/addon-generation"
	// NotReadyMessageAnnotation on an Addon workload names, in the operator's words, what it means when the
	// workload is not ready ("site cache unavailable"); the Addon's status message starts with it.
	NotReadyMessageAnnotation = "rlark.io/not-ready-message"
)

func addonGeneration(mgmtAddon *rlarkv1alpha1.Addon) string {
	return strconv.FormatInt(mgmtAddon.Generation, 10)
}

var errAddonCleanupPending = errors.New("addon resource deletion pending")

// deleteOwned deletes one listed resource of the Addon as it was listed (one relabelled or replaced since is
// not deleted), and sets pending when a deletion was asked for: the cleanup is done once a pass finds nothing.
func (r *pullReconciler) deleteOwned(ctx context.Context, item client.Object, pending *error) error {
	uid := item.GetUID()
	version := item.GetResourceVersion()
	if err := r.c.LocalKubeClient.Delete(ctx, item, client.Preconditions{UID: &uid, ResourceVersion: &version}); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return nil
		}
		return fmt.Errorf("delete addon resource %s/%s: %w", item.GetNamespace(), item.GetName(), err)
	}
	*pending = errAddonCleanupPending
	return nil
}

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
	owned := client.MatchingLabels{addons.LabelAddonName: mgmtAddon.Name, addons.LabelAddonUID: string(mgmtAddon.UID)}
	var pending error
	for _, list := range ownedResourceLists() {
		if err := r.c.LocalKubeClient.List(ctx, list, owned); err != nil {
			return fmt.Errorf("list addon resources %T: %w", list, err)
		}
		for _, item := range extractItems(list) {
			if item.GetAnnotations()[AddonGenerationAnnotation] != addonGeneration(mgmtAddon) {
				if err := r.deleteOwned(ctx, item, &pending); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// preparer returns what is done to each rendered object before it is applied: its volumes that name an RLark
// storage are resolved (from the storage views in cluster, the Addon's management namespace, read once for the
// Addon), and its DaemonSet is made one RLark rolls. The error is the Addon's status message.
func (r *pullReconciler) preparer(ctx context.Context, cluster string) func(*unstructured.Unstructured) error {
	var storageViews []storageref.View
	return func(obj *unstructured.Unstructured) error {
		if err := r.resolveStorage(ctx, obj, cluster, &storageViews); err != nil {
			return fmt.Errorf("storage: %v", err)
		}
		if err := rollDaemonSet(obj); err != nil {
			return fmt.Errorf("%s/%s: %v", obj.GetKind(), obj.GetName(), err)
		}
		return nil
	}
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
	if strategy == string(appsv1.OnDeleteDaemonSetStrategyType) && !annotated {
		return nil
	}
	var policy rlarkv1alpha1.RolloutPolicy
	if annotated {
		var err error
		if policy, err = rlarkv1alpha1.ParseRolloutPolicy(annotation); err != nil {
			return err
		}
	}
	if written, found, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec", "updateStrategy", "rollingUpdate", "maxUnavailable"); found && policy.MaxUnavailable == nil {
		bound := intstr.Parse(fmt.Sprint(written))
		policy.MaxUnavailable = &bound
	}
	obj.SetAnnotations(mergeMaps(obj.GetAnnotations(), map[string]string{rlarkv1alpha1.RolloutAnnotation: policy.Annotation()}))
	return unstructured.SetNestedMap(obj.Object, map[string]interface{}{"type": string(appsv1.OnDeleteDaemonSetStrategyType)}, "spec", "updateStrategy")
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
	manifests, err := item.Render(mgmtAddon.Spec.Values, apis.Namespace, mgmtAddon.Name, string(mgmtAddon.UID))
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
// never adopted; obj keeps the live image pull credentials while the workload's Pods are all ready (a
// DaemonSet's: while none on a Ready node fails to pull an image).
func (r *pullReconciler) alreadyApplied(ctx context.Context, obj, existing *unstructured.Unstructured, mgmtAddon *rlarkv1alpha1.Addon) (bool, error) {
	owner := existing.GetLabels()
	if owner[addons.LabelAddonName] != mgmtAddon.Name || owner[addons.LabelAddonUID] != string(mgmtAddon.UID) {
		return false, fmt.Errorf("ownership conflict for %s/%s", obj.GetKind(), client.ObjectKeyFromObject(obj))
	}
	sameGeneration := existing.GetAnnotations()[AddonGenerationAnnotation] == addonGeneration(mgmtAddon)
	ready, _, _ := unstructured.NestedInt64(existing.Object, "status", "readyReplicas")
	pods, _, _ := unstructured.NestedInt64(existing.Object, "status", "replicas")
	keepPulls := ready == pods
	if obj.GetKind() == "DaemonSet" {
		var daemonSet appsv1.DaemonSet
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(existing.Object, &daemonSet); err != nil {
			return false, fmt.Errorf("read DaemonSet %s: %w", existing.GetName(), err)
		}
		waits, err := rollout.WaitsForImage(ctx, r.c.LocalKubeClient, &daemonSet)
		if err != nil {
			return false, err
		}
		keepPulls = !waits
	}
	if sameGeneration && keepPulls {
		// The credentials given by image name are not a reason to replace the ready Pods of an Addon that has not
		// changed (a credential that comes to match, or is deleted): they are taken with the Addon's next change,
		// or at once while a Pod may be waiting for the very credential.
		if pulls, found, _ := unstructured.NestedFieldCopy(existing.Object, "spec", "template", "spec", "imagePullSecrets"); found {
			_ = unstructured.SetNestedField(obj.Object, pulls, "spec", "template", "spec", "imagePullSecrets")
		} else {
			unstructured.RemoveNestedField(obj.Object, "spec", "template", "spec", "imagePullSecrets")
		}
	}
	return sameGeneration && desiredFieldsMatch(obj, existing), nil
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
		if ds.Spec.UpdateStrategy.Type != appsv1.OnDeleteDaemonSetStrategyType || rollout.Rolled(&ds) {
			continue
		}
		pods := &corev1.PodList{}
		if err := r.c.LocalKubeClient.List(ctx, pods, client.InNamespace(ds.Namespace), client.MatchingLabels(ds.Spec.Selector.MatchLabels)); err != nil {
			return err
		}
		for i := range pods.Items {
			pod := &pods.Items[i]
			containers := slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses)
			running := slices.ContainsFunc(containers, func(s corev1.ContainerStatus) bool { return s.State.Running != nil })
			outdated := pod.Labels["pod-template-generation"] != ds.Annotations[appsv1.DeprecatedTemplateGeneration]
			if !outdated || running || !slices.ContainsFunc(containers, rollout.PullFails) || pod.DeletionTimestamp != nil {
				continue
			}
			log.FromContext(ctx).Info("replacing an outdated Pod that cannot pull its image", "pod", pod.Name, "node", pod.Spec.NodeName)
			if err := r.c.LocalKubeClient.Delete(ctx, pod, client.Preconditions{UID: &pod.UID}); client.IgnoreNotFound(err) != nil {
				return err
			}
		}
	}
	return nil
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
		pods := &corev1.PodList{}
		if err := r.c.LocalKubeClient.List(ctx, pods, client.InNamespace(d.Namespace), client.MatchingLabels(d.Spec.Selector.MatchLabels)); err != nil {
			return err
		}
		for i := range pods.Items {
			pod := &pods.Items[i]
			if pod.Spec.NodeName == "" || pod.DeletionTimestamp != nil {
				continue
			}
			node := &corev1.Node{}
			if err := r.c.LocalKubeClient.Get(ctx, types.NamespacedName{Name: pod.Spec.NodeName}, node); client.IgnoreNotFound(err) != nil {
				return err
			}
			if labels.SelectorFromSet(selector).Matches(labels.Set(node.Labels)) {
				continue
			}
			log.FromContext(ctx).Info("replacing a Pod on a node its selector no longer matches", "pod", pod.Name, "node", pod.Spec.NodeName)
			if err := r.c.LocalKubeClient.Delete(ctx, pod, client.Preconditions{UID: &pod.UID}); client.IgnoreNotFound(err) != nil {
				return err
			}
		}
	}
	return nil
}

// deploymentNotReady is empty for a Deployment whose Pods are all of its current template and ready (Pods of an
// older template, a rollout stuck on an image pull, say, do not count); otherwise it says what is missing.
func (r *pullReconciler) deploymentNotReady(ctx context.Context, d *appsv1.Deployment) string {
	if d.Status.ObservedGeneration >= d.Generation && d.Status.UpdatedReplicas >= *d.Spec.Replicas && d.Status.Replicas <= d.Status.UpdatedReplicas && d.Status.ReadyReplicas >= *d.Spec.Replicas {
		return ""
	}
	msg := fmt.Sprintf("Deployment %s: %d/%d updated, %d ready", d.Name, d.Status.UpdatedReplicas, *d.Spec.Replicas, d.Status.ReadyReplicas)
	if why := r.podState(ctx, d.Namespace, d.Spec.Selector.MatchLabels); why != "" {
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
	if ds.Status.ObservedGeneration < ds.Generation {
		return fmt.Sprintf("DaemonSet %s: not yet observed", ds.Name), nil
	}
	// A DaemonSet meant for one class of nodes (a robot's, say) is fine on a
	// cluster without such nodes; one meant for every node is not.
	pod := ds.Spec.Template.Spec
	if ds.Status.DesiredNumberScheduled == 0 && len(pod.NodeSelector) == 0 && (pod.Affinity == nil || pod.Affinity.NodeAffinity == nil) {
		return fmt.Sprintf("DaemonSet %s: no nodes scheduled", ds.Name), nil
	}
	if rollout.Rolled(ds) {
		policy, err := rlarkv1alpha1.ParseRolloutPolicy(ds.Annotations[rlarkv1alpha1.RolloutAnnotation])
		if err != nil {
			return "", err
		}
		waiting, err := r.daemonSetWaitingOn(ctx, ds, &policy)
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
	// Under OnDelete the Pods take a new template only when someone replaces them (csi-driver-rclone keeps
	// a node's mounts that way), so not-yet-updated Pods are what was asked for, not an unfinished rollout.
	rolling := ds.Spec.UpdateStrategy.Type != appsv1.OnDeleteDaemonSetStrategyType
	if (rolling && ds.Status.UpdatedNumberScheduled < ds.Status.DesiredNumberScheduled) || ds.Status.NumberReady < ds.Status.DesiredNumberScheduled {
		waiting, err := r.daemonSetWaitingOn(ctx, ds, nil)
		if err != nil {
			return "", err
		}
		message := fmt.Sprintf("DaemonSet %s: %d/%d ready", ds.Name, ds.Status.NumberReady, ds.Status.DesiredNumberScheduled)
		if len(waiting) > 0 {
			message += "; waiting on " + strings.Join(waiting, ", ")
		}
		return message, nil
	}
	return "", nil
}

// podState says why a workload is not ready, from its first not-ready Pod that tells: the init container still
// running and the last line it logged (a prewarm reports its progress there), a container waiting on an image pull
// or a crash, or the scheduler's reason. Empty when nothing more specific is known.
func (r *pullReconciler) podState(ctx context.Context, namespace string, selector map[string]string) string {
	pods := &corev1.PodList{}
	if err := r.c.LocalKubeClient.List(ctx, pods, client.InNamespace(namespace), client.MatchingLabels(selector)); err != nil {
		return ""
	}
	for _, pod := range pods.Items {
		if podReady(&pod) {
			continue
		}
		for _, s := range pod.Status.InitContainerStatuses {
			if s.State.Running != nil {
				return fmt.Sprintf("init container %s running since %s: %s", s.Name, s.State.Running.StartedAt.Format("15:04:05"), r.lastLogLine(ctx, &pod, s.Name))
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
		if why := notScheduled(&pod); why != "" {
			return why
		}
	}
	return ""
}

func (r *pullReconciler) lastLogLine(ctx context.Context, pod *corev1.Pod, container string) string {
	tail := int64(1)
	raw, err := r.logs.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, &corev1.PodLogOptions{Container: container, TailLines: &tail}).DoRaw(ctx)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// daemonSetWaitingOn names, sorted, the nodes a DaemonSet waits for and why. Without a rollout policy every Pod
// that is not ready counts. One RLark rolls waits only on Ready nodes: for a Pod not ready, or of the old template
// once its node is idle if the policy asks for that. A Pod the scheduler placed on no node is named itself.
func (r *pullReconciler) daemonSetWaitingOn(ctx context.Context, ds *appsv1.DaemonSet, policy *rlarkv1alpha1.RolloutPolicy) ([]string, error) {
	pods := &corev1.PodList{}
	if err := r.c.LocalKubeClient.List(ctx, pods, client.InNamespace(ds.Namespace), client.MatchingLabels(ds.Spec.Selector.MatchLabels)); err != nil {
		return nil, err
	}
	var waiting []string
	for _, pod := range pods.Items {
		ready := podReady(&pod)
		outdated := policy != nil && pod.Labels["pod-template-generation"] != ds.Annotations[appsv1.DeprecatedTemplateGeneration]
		if ready && !outdated {
			continue
		}
		if pod.Spec.NodeName == "" {
			waiting = append(waiting, fmt.Sprintf("Pod %s (%s)", pod.Name, notScheduled(&pod)))
			continue
		}
		node := &corev1.Node{}
		err := r.c.LocalKubeClient.Get(ctx, client.ObjectKey{Name: pod.Spec.NodeName}, node)
		if policy == nil {
			reason := "node not found"
			if err == nil {
				reason = podWaitReason(&pod, node)
			}
			waiting = append(waiting, fmt.Sprintf("%s (%s)", pod.Spec.NodeName, reason))
			continue
		}
		switch {
		case err != nil && !apierrors.IsNotFound(err):
			return nil, err
		case err != nil || !rollout.NodeReady(node):
			// A rolled DaemonSet does not wait on a node that is gone or off.
		case !ready:
			waiting = append(waiting, fmt.Sprintf("%s (%s)", pod.Spec.NodeName, podWaitReason(&pod, node)))
		case !policy.WhenIdle || rollout.Idle(node):
			waiting = append(waiting, pod.Spec.NodeName+" (to be updated)")
		}
	}
	sort.Strings(waiting)
	return waiting, nil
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

func podReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

func podWaitReason(pod *corev1.Pod, node *corev1.Node) string {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady && condition.Status != corev1.ConditionTrue {
			return "node NotReady"
		}
	}
	// Init containers first: while one is stuck, the others say only PodInitializing.
	for _, status := range slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses) {
		if status.State.Waiting != nil {
			return status.State.Waiting.Reason
		}
	}
	return string(pod.Status.Phase)
}

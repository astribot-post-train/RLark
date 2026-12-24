package addon

import (
	"context"
	"errors"
	"strconv"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
)

type failOnceUpdateClient struct {
	client.Client
	fail bool
}

func (c *failOnceUpdateClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if c.fail {
		c.fail = false
		return errors.New("temporary update failure")
	}
	return c.Client.Update(ctx, obj, opts...)
}

func TestApplyObjectRetriesAfterUpdateFailure(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid", ResourceVersion: "1"}}
	makeConfig := func(value string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "v1", "kind": "ConfigMap",
			"metadata": map[string]interface{}{"name": "test", "namespace": "rlark-system", "labels": map[string]interface{}{"rlark.io/addon-name": "a", "rlark.io/addon-uid": "uid"}, "annotations": map[string]interface{}{AddonGenerationAnnotation: "1"}},
			"data":     map[string]interface{}{"key": value},
		}}
	}
	cl := &failOnceUpdateClient{Client: fake.NewClientBuilder().WithObjects(makeConfig("old")).Build(), fail: true}
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	if err := r.applyObject(ctx, makeConfig("new"), addon); err == nil {
		t.Fatal("update failure was ignored")
	}
	if err := r.applyObject(ctx, makeConfig("new"), addon); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	got := makeConfig("old")
	if err := cl.Get(ctx, types.NamespacedName{Name: "test", Namespace: "rlark-system"}, got); err != nil {
		t.Fatal(err)
	}
	if value, _, _ := unstructured.NestedString(got.Object, "data", "key"); value != "new" {
		t.Fatalf("retry left value %q", value)
	}
}

func TestApplyObjectRepairsOwnedDriftAndRejectsForeignObjects(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "csi", UID: types.UID("addon-uid"), Generation: 42}}
	makeObject := func(uid string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "driver", "namespace": "rlark-system", "labels": map[string]interface{}{"rlark.io/addon-name": "csi", "rlark.io/addon-uid": uid}, "annotations": map[string]interface{}{AddonGenerationAnnotation: "42"}},
			"spec":     map[string]interface{}{"template": map[string]interface{}{"spec": map[string]interface{}{"nodeSelector": map[string]interface{}{"kubernetes.io/hostname": "worker"}}}},
		}}
	}
	for _, tt := range []struct {
		name, uid string
		wantErr   bool
	}{{"owned", "addon-uid", false}, {"different instance", "other", true}, {"unowned", "", true}} {
		t.Run(tt.name, func(t *testing.T) {
			live := makeObject(tt.uid)
			unstructured.RemoveNestedField(live.Object, "spec", "template", "spec", "nodeSelector")
			cl := fake.NewClientBuilder().WithObjects(live).Build()
			r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
			err := r.applyObject(ctx, makeObject("addon-uid"), addon)
			if (err != nil) != tt.wantErr {
				t.Fatalf("apply: %v", err)
			}
			got := makeObject(tt.uid)
			if err := cl.Get(ctx, types.NamespacedName{Name: "driver", Namespace: "rlark-system"}, got); err != nil {
				t.Fatal(err)
			}
			_, found, err := unstructured.NestedMap(got.Object, "spec", "template", "spec", "nodeSelector")
			if err != nil || found == tt.wantErr {
				t.Fatalf("selector found=%v err=%v", found, err)
			}
			if !tt.wantErr {
				version := got.GetResourceVersion()
				if err := r.applyObject(ctx, makeObject("addon-uid"), addon); err != nil {
					t.Fatal(err)
				}
				if err := cl.Get(ctx, types.NamespacedName{Name: "driver", Namespace: "rlark-system"}, got); err != nil {
					t.Fatal(err)
				}
				if got.GetResourceVersion() != version {
					t.Fatal("unchanged object updated again")
				}
			}
		})
	}
}

func TestDesiredFieldsMatchAllowsDefaultedFields(t *testing.T) {
	desired := &unstructured.Unstructured{Object: map[string]interface{}{"spec": map[string]interface{}{"replicas": int64(1)}}}
	existing := &unstructured.Unstructured{Object: map[string]interface{}{"spec": map[string]interface{}{"replicas": int64(1), "defaulted": "value"}}}
	if !desiredFieldsMatch(desired, existing) {
		t.Fatal("server-defaulted field considered drift")
	}
}

func TestDesiredFieldsMatchDetectsZeroValuesAndListDrift(t *testing.T) {
	for _, pair := range [][2]interface{}{{false, true}, {int64(0), int64(1)}, {"", "nonempty"}, {[]interface{}{"one"}, []interface{}{"one", "two"}}} {
		if desiredValueMatches(pair[0], pair[1]) {
			t.Errorf("accepted drift: wanted %#v, got %#v", pair[0], pair[1])
		}
	}
}

func TestSecretStringDataComparedAsStoredData(t *testing.T) {
	desired := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "v1", "kind": "Secret", "stringData": map[string]interface{}{"key": "value"}}}
	existing := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "v1", "kind": "Secret", "data": map[string]interface{}{"key": "dmFsdWU="}}}
	if !desiredFieldsMatch(desired, existing) {
		t.Fatal("equivalent Secret treated as drift")
	}
	existing.Object["data"] = map[string]interface{}{"key": "b3RoZXI="}
	if desiredFieldsMatch(desired, existing) {
		t.Fatal("Secret drift ignored")
	}
	if _, ok := desired.Object["stringData"]; !ok {
		t.Fatal("comparison mutated desired object")
	}
}

func TestApplyObjectInjectsDistributedImagePullSecrets(t *testing.T) {
	ctx := context.Background()
	credential := func(name, registry string) *corev1.Secret {
		return &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "rlark-system", Labels: map[string]string{"rlark.io/image-registry-credential": "true"}, Annotations: map[string]string{"rlark.io/registry": registry}},
			Type:       corev1.SecretTypeDockerConfigJson,
			Data:       map[string][]byte{corev1.DockerConfigJsonKey: []byte("{}")},
		}
	}
	cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(credential("ir-site", "registry.rlark.internal:5443"), credential("ir-other", "other.example:5000")).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "u", ResourceVersion: "1"}}
	objs, err := parseManifest([]byte(`apiVersion: apps/v1
kind: DaemonSet
metadata: {name: d, namespace: rlark-system}
spec:
  selector: {matchLabels: {app: d}}
  template:
    metadata: {labels: {app: d}}
    spec:
      containers: [{name: c, image: "registry.rlark.internal:5443/fleet/robot@sha256:0000000000000000000000000000000000000000000000000000000000000000"}]
`))
	if err != nil {
		t.Fatal(err)
	}
	injectLabels(objs[0], addon.Name, string(addon.UID))
	objs[0].SetAnnotations(map[string]string{AddonGenerationAnnotation: strconv.FormatInt(addon.Generation, 10)})
	if err := r.applyObject(ctx, objs[0], addon); err != nil {
		t.Fatal(err)
	}
	var got appsv1.DaemonSet
	if err := cl.Get(ctx, types.NamespacedName{Name: "d", Namespace: "rlark-system"}, &got); err != nil {
		t.Fatal(err)
	}
	if secrets := got.Spec.Template.Spec.ImagePullSecrets; len(secrets) != 1 || secrets[0].Name != "ir-site" {
		t.Fatalf("imagePullSecrets = %v, want [ir-site]", secrets)
	}

	// A credential that comes to match the unchanged Addon's images (live 11-17: the cloud's moved to the
	// registry's name) replaces none of its Pods; the Addon's next change takes it.
	if err := cl.Create(ctx, credential("ir-cloud", "registry.rlark.internal:5443")); err != nil {
		t.Fatal(err)
	}
	apply := func() appsv1.DaemonSet {
		t.Helper()
		again := objs[0].DeepCopy()
		unstructured.RemoveNestedField(again.Object, "spec", "template", "spec", "imagePullSecrets")
		again.SetAnnotations(map[string]string{AddonGenerationAnnotation: strconv.FormatInt(addon.Generation, 10)})
		if err := r.applyObject(ctx, again, addon); err != nil {
			t.Fatal(err)
		}
		var daemonSet appsv1.DaemonSet
		if err := cl.Get(ctx, types.NamespacedName{Name: "d", Namespace: "rlark-system"}, &daemonSet); err != nil {
			t.Fatal(err)
		}
		return daemonSet
	}
	if same := apply(); same.ResourceVersion != got.ResourceVersion {
		t.Fatalf("an unchanged Addon's DaemonSet was written: pulls with %v", same.Spec.Template.Spec.ImagePullSecrets)
	}
	addon.Generation++
	if changed := apply(); len(changed.Spec.Template.Spec.ImagePullSecrets) != 2 {
		t.Fatalf("after the Addon changed it pulls with %v", changed.Spec.Template.Spec.ImagePullSecrets)
	}

	// A credential that comes to match replaces no Pod while a robot is off, nor while its Pod starts after the
	// robot is switched on; a Pod that cannot pull may be waiting for it, and the unchanged Addon takes it at once.
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "robot"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown}}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "d-1", Namespace: "rlark-system", Labels: map[string]string{"app": "d"}}, Spec: corev1.PodSpec{NodeName: "robot"}}
	for _, object := range []client.Object{node, pod, credential("ir-late", "registry.rlark.internal:5443")} {
		if err := cl.Create(ctx, object); err != nil {
			t.Fatal(err)
		}
	}
	waiting := apply()
	waiting.Status.DesiredNumberScheduled = 1
	if err := cl.Status().Update(ctx, &waiting); err != nil {
		t.Fatal(err)
	}
	if off := apply(); len(off.Spec.Template.Spec.ImagePullSecrets) != 2 {
		t.Fatalf("with a robot off the unchanged Addon pulls with %v", off.Spec.Template.Spec.ImagePullSecrets)
	}
	node.Status.Conditions[0].Status = corev1.ConditionTrue
	if err := cl.Status().Update(ctx, node); err != nil {
		t.Fatal(err)
	}
	if starting := apply(); len(starting.Spec.Template.Spec.ImagePullSecrets) != 2 {
		t.Fatalf("with a Pod starting the unchanged Addon pulls with %v", starting.Spec.Template.Spec.ImagePullSecrets)
	}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "c", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}}
	if err := cl.Status().Update(ctx, pod); err != nil {
		t.Fatal(err)
	}
	if healed := apply(); len(healed.Spec.Template.Spec.ImagePullSecrets) != 3 {
		t.Fatalf("with a Pod that cannot pull it pulls with %v", healed.Spec.Template.Spec.ImagePullSecrets)
	}
}

// A status write changes the management Addon's resourceVersion but not its generation. The local object,
// already rendered from that generation and unchanged, must not be written again: an annotation update
// moves a Deployment's generation, and the Addon would read as not ready on every reconciliation.
func TestApplyObjectLeavesAnUnchangedObjectAloneAcrossStatusWrites(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "site-registry", UID: types.UID("addon-uid"), Generation: 3, ResourceVersion: "1001"}}
	makeObject := func() *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment",
			"metadata": map[string]interface{}{"name": "site-registry", "namespace": "rlark-system", "labels": map[string]interface{}{"rlark.io/addon-name": "site-registry", "rlark.io/addon-uid": "addon-uid"}, "annotations": map[string]interface{}{AddonGenerationAnnotation: "3"}},
			"spec":     map[string]interface{}{"template": map[string]interface{}{"spec": map[string]interface{}{"hostNetwork": true}}},
		}}
	}
	cl := fake.NewClientBuilder().WithObjects(makeObject()).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	before := makeObject()
	if err := cl.Get(ctx, types.NamespacedName{Name: "site-registry", Namespace: "rlark-system"}, before); err != nil {
		t.Fatal(err)
	}
	addon.ResourceVersion = "1002"
	if err := r.applyObject(ctx, makeObject(), addon); err != nil {
		t.Fatal(err)
	}
	after := makeObject()
	if err := cl.Get(ctx, types.NamespacedName{Name: "site-registry", Namespace: "rlark-system"}, after); err != nil {
		t.Fatal(err)
	}
	if after.GetResourceVersion() != before.GetResourceVersion() {
		t.Fatalf("object written again after a status-only change: resourceVersion %s -> %s", before.GetResourceVersion(), after.GetResourceVersion())
	}
}

// An Addon's DaemonSet lands as one RLark rolls: OnDelete, with the policy as its annotation. What the template
// says of a rolling update is the policy's bound; a template that says OnDelete without the annotation keeps its
// Pods until someone replaces them.
func TestAddonDaemonSetsAreRolledByRLark(t *testing.T) {
	daemonSet := func(annotations map[string]interface{}, strategy map[string]interface{}) *unstructured.Unstructured {
		obj := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "DaemonSet",
			"metadata": map[string]interface{}{"name": "d"},
			"spec":     map[string]interface{}{},
		}}
		if annotations != nil {
			_ = unstructured.SetNestedMap(obj.Object, annotations, "metadata", "annotations")
		}
		if strategy != nil {
			_ = unstructured.SetNestedMap(obj.Object, strategy, "spec", "updateStrategy")
		}
		return obj
	}
	for _, test := range []struct {
		name     string
		obj      *unstructured.Unstructured
		policy   string
		strategy string
	}{
		{name: "nothing said", obj: daemonSet(nil, nil), policy: `{}`, strategy: "OnDelete"},
		{name: "a rolling update's bound", obj: daemonSet(nil, map[string]interface{}{"type": "RollingUpdate", "rollingUpdate": map[string]interface{}{"maxUnavailable": "100%"}}), policy: `{"maxUnavailable":"100%"}`, strategy: "OnDelete"},
		{name: "a number", obj: daemonSet(nil, map[string]interface{}{"rollingUpdate": map[string]interface{}{"maxUnavailable": int64(2)}}), policy: `{"maxUnavailable":2}`, strategy: "OnDelete"},
		{name: "the template's policy", obj: daemonSet(map[string]interface{}{rlarkv1alpha1.RolloutAnnotation: `{"whenIdle":true}`}, nil), policy: `{"whenIdle":true}`, strategy: "OnDelete"},
		{name: "replaced by hand", obj: daemonSet(nil, map[string]interface{}{"type": "OnDelete"}), policy: "", strategy: "OnDelete"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := rollDaemonSet(test.obj); err != nil {
				t.Fatal(err)
			}
			strategy, _, _ := unstructured.NestedMap(test.obj.Object, "spec", "updateStrategy")
			if policy := test.obj.GetAnnotations()[rlarkv1alpha1.RolloutAnnotation]; policy != test.policy || strategy["type"] != test.strategy || strategy["rollingUpdate"] != nil {
				t.Fatalf("policy=%q strategy=%v", policy, strategy)
			}
		})
	}
	bad := daemonSet(map[string]interface{}{rlarkv1alpha1.RolloutAnnotation: `ten percent`}, nil)
	if err := rollDaemonSet(bad); err == nil {
		t.Fatal("a rollout annotation that is no policy was accepted")
	}
	deployment := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]interface{}{"name": "d"}}}
	if err := rollDaemonSet(deployment); err != nil || deployment.GetAnnotations() != nil {
		t.Fatalf("a Deployment was changed: %v %v", err, deployment.Object)
	}
}

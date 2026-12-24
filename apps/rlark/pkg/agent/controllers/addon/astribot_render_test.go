package addon

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
)

// An Addon is rendered from the Package the control plane published for its name and version, once for each of
// its revisions. What a later agent would make of it, or of a Package that has changed or gone, changes nothing
// of an Addon that has not changed itself; a new revision is rendered from its own Package.
func TestAddonIsRenderedFromItsPublishedPackageOncePerRevision(t *testing.T) {
	ctx := context.Background()
	a := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "robot", Namespace: "test", UID: "uid", Generation: 1, Finalizers: []string{AddonFinalizer}},
		Spec: rlarkv1alpha1.AddonSpec{AddonName: "robot", Version: "v1", Values: map[string]string{"image": "robot@sha256:1"}}}
	mgmt, local, r := addonTestClients(t, a, robotPackage("v1", "first"))
	req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(a)}
	profile := func() map[string]string {
		t.Helper()
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatal(err)
		}
		var config corev1.ConfigMap
		if err := local.Get(ctx, types.NamespacedName{Name: "robot-profile", Namespace: "rlark-system"}, &config); err != nil {
			t.Fatal(err)
		}
		return config.Data
	}
	if got := profile(); got["image"] != "robot@sha256:1" || got["content"] != "first" {
		t.Fatalf("rendered %v", got)
	}

	// The same revision, and its Package reads differently now (as a catalog compiled into another agent would).
	other := robotPackage("v1", "other")
	if err := mgmt.Delete(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := mgmt.Create(ctx, robotPackage("v1", "other")); err != nil {
		t.Fatal(err)
	}
	if got := profile(); got["content"] != "first" {
		t.Fatalf("an Addon that did not change was rendered again: %v", got)
	}
	// Nor does it need its Package any more, and what someone changed in the cluster is put back.
	if err := mgmt.Delete(ctx, robotPackage("v1", "other")); err != nil {
		t.Fatal(err)
	}
	var config corev1.ConfigMap
	if err := local.Get(ctx, types.NamespacedName{Name: "robot-profile", Namespace: "rlark-system"}, &config); err != nil {
		t.Fatal(err)
	}
	config.Data = map[string]string{"content": "drift"}
	if err := local.Update(ctx, &config); err != nil {
		t.Fatal(err)
	}
	if got := profile(); got["content"] != "first" || got["image"] != "robot@sha256:1" {
		t.Fatalf("without its Package the Addon's object reads %v", got)
	}

	// A new revision: the next version, from that version's Package.
	if err := mgmt.Create(ctx, robotPackage("v2", "second")); err != nil {
		t.Fatal(err)
	}
	var current rlarkv1alpha1.Addon
	if err := mgmt.Get(ctx, req.NamespacedName, &current); err != nil {
		t.Fatal(err)
	}
	current.Spec.Version, current.Generation = "v2", 2
	if err := mgmt.Update(ctx, &current); err != nil {
		t.Fatal(err)
	}
	if got := profile(); got["content"] != "second" {
		t.Fatalf("the new revision was not rendered from its Package: %v", got)
	}
}

// A revision whose Package was not published is not rendered from anything else. An Addon that is as it was (the
// agent was replaced) keeps its objects and its phase and says what is missing; a new revision has failed.
func TestAddonWithoutItsPackageIsLeftAsItIs(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name     string
		observed int64
		phase    rlarkv1alpha1.AddonPhase
		want     rlarkv1alpha1.AddonPhase
	}{
		{name: "as it was", observed: 3, phase: rlarkv1alpha1.AddonPhaseReady, want: rlarkv1alpha1.AddonPhaseReady},
		{name: "a new revision", observed: 2, phase: rlarkv1alpha1.AddonPhaseReady, want: rlarkv1alpha1.AddonPhaseFailed},
		{name: "never installed", want: rlarkv1alpha1.AddonPhaseFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			// csi-driver-rclone is in the catalog compiled into this agent, which is not where an Addon is rendered from.
			a := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "csi-driver-rclone", Namespace: "test", UID: "uid", Generation: 3, Finalizers: []string{AddonFinalizer}},
				Spec:   rlarkv1alpha1.AddonSpec{AddonName: "csi-driver-rclone", Version: "v0.1.0"},
				Status: rlarkv1alpha1.AddonStatus{Phase: test.phase, ObservedGeneration: test.observed}}
			mgmt, local, r := addonTestClients(t, a)
			running := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "csi-driver-rclone-node", Namespace: "rlark-system", Labels: map[string]string{"rlark.io/addon-name": "csi-driver-rclone", "rlark.io/addon-uid": "uid"}},
				Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "rclone", Image: "as-it-runs"}}}}}}
			if err := local.Create(ctx, running); err != nil {
				t.Fatal(err)
			}
			before := running.ResourceVersion
			if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(a)}); err != nil {
				t.Fatal(err)
			}
			var got rlarkv1alpha1.Addon
			if err := mgmt.Get(ctx, client.ObjectKeyFromObject(a), &got); err != nil {
				t.Fatal(err)
			}
			if got.Status.Phase != test.want || !strings.HasPrefix(got.Status.Message, "PackageMissing: version \"v0.1.0\" of addon \"csi-driver-rclone\"") {
				t.Fatalf("phase=%s message=%q", got.Status.Phase, got.Status.Message)
			}
			var daemonSets appsv1.DaemonSetList
			var deployments appsv1.DeploymentList
			if err := local.List(ctx, &daemonSets); err != nil {
				t.Fatal(err)
			}
			if err := local.List(ctx, &deployments); err != nil {
				t.Fatal(err)
			}
			if len(daemonSets.Items) != 1 || daemonSets.Items[0].ResourceVersion != before || len(deployments.Items) != 0 {
				t.Fatalf("the Addon's objects were touched: %d DaemonSets (resourceVersion %s, was %s), %d Deployments", len(daemonSets.Items), daemonSets.Items[0].ResourceVersion, before, len(deployments.Items))
			}
		})
	}
}

// publishedBuiltIn is the Package of a built-in item as the control plane publishes it to a cluster, under version.
func publishedBuiltIn(t *testing.T, name, version, cluster string) *corev1.ConfigMap {
	t.Helper()
	item, ok := addons.Catalog.Get(name)
	if !ok {
		t.Fatalf("%s is not built in", name)
	}
	pkg := addons.PackageOf(item)
	pkg.Version = version
	return pkg.ConfigMap(cluster)
}

// robotPackage is a published Package of one ConfigMap that says which content it was rendered from.
func robotPackage(version, content string) *corev1.ConfigMap {
	return addons.Package{Name: "robot", Version: version, Files: map[string]string{
		"addon.yaml":   "name: robot\nversion: " + version + "\nparameters:\n- {name: image, type: string, required: true}\n",
		"profile.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: robot-profile}\ndata: {image: \"{{ .Values.image }}\", content: " + content + "}\n",
	}}.ConfigMap("test")
}

func addonTestClients(t *testing.T, management ...client.Object) (client.Client, client.Client, *pullReconciler) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	mgmt := fake.NewClientBuilder().WithScheme(scheme).WithObjects(management...).WithStatusSubresource(&rlarkv1alpha1.Addon{}).Build()
	local := fake.NewClientBuilder().WithScheme(scheme).Build()
	return mgmt, local, &pullReconciler{c: &Controller{Controller: base.Controller{ManagementClient: mgmt, LocalKubeClient: local, AgentType: string(rlarkv1alpha1.AgentTypeKubernetes)}}}
}

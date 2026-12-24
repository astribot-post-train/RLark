package addon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	nodev1 "k8s.io/api/node/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
)

func TestCleanupAddonOnlyDeletesCurrentInstanceAndWaits(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "current"}}
	makeConfig := func(name, uid string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "rlark-system", UID: types.UID(name + "-uid"), Labels: map[string]string{"rlark.io/addon-name": "a", "rlark.io/addon-uid": uid}}}
	}
	cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(makeConfig("owned", "current"), makeConfig("other", "old"), makeConfig("legacy", ""),
		&nodev1.RuntimeClass{ObjectMeta: metav1.ObjectMeta{Name: "nvidia", UID: "nvidia-uid", Labels: map[string]string{"rlark.io/addon-name": "a", "rlark.io/addon-uid": "current"}}}).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	if err := r.cleanupAddon(ctx, addon); !errors.Is(err, errAddonCleanupPending) {
		t.Fatalf("first cleanup = %v, want pending", err)
	}
	if err := r.cleanupAddon(ctx, addon); err != nil {
		t.Fatalf("second cleanup = %v", err)
	}
	if err := cl.Get(ctx, types.NamespacedName{Name: "nvidia"}, &nodev1.RuntimeClass{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the RuntimeClass outlives its Addon and blocks the next install: %v", err)
	}
	for _, name := range []string{"other", "legacy"} {
		var got corev1.ConfigMap
		if err := cl.Get(ctx, types.NamespacedName{Name: name, Namespace: "rlark-system"}, &got); err != nil {
			t.Fatalf("unowned resource %s removed: %v", name, err)
		}
	}
}

// What an Addon renders of a kind that is not listed stays behind when it is uninstalled.
func TestEveryKindTheCatalogRendersIsCleanedUp(t *testing.T) {
	owned := map[string]bool{}
	for _, list := range ownedResourceLists() {
		items := reflect.ValueOf(list).Elem().FieldByName("Items")
		items.Set(reflect.MakeSlice(items.Type(), 1, 1))
		owned[items.Type().Elem().Name()] = len(extractItems(list)) == 1
	}
	manifests, err := filepath.Glob("../../../addons/catalog/*/manifests/*.yaml")
	if err != nil || len(manifests) == 0 {
		t.Fatalf("no catalog manifests: %v", err)
	}
	for _, path := range manifests {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, kind := range regexp.MustCompile(`(?m)^kind: (\w+)`).FindAllStringSubmatch(string(raw), -1) {
			if !owned[kind[1]] {
				t.Errorf("%s: %s is not cleaned up", path, kind[1])
			}
		}
	}
}

// A value that turns a part of an Addon off (site-registry's empty prewarm) leaves that part's objects behind
// unless the agent removes what the revision no longer renders; this instance's other objects and others' stay.
func TestPruneDeletesWhatTheRevisionNoLongerRenders(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "current", Generation: 8}}
	makeDeployment := func(name, uid, generation string) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "rlark-system", UID: types.UID(name + "-uid"),
			Labels:      map[string]string{"rlark.io/addon-name": "a", "rlark.io/addon-uid": uid},
			Annotations: map[string]string{AddonGenerationAnnotation: generation}}}
	}
	cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(
		makeDeployment("cache", "current", "8"), makeDeployment("prewarm", "current", "7"), makeDeployment("foreign", "old", "7")).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	if err := r.pruneUnrendered(ctx, addon); err != nil {
		t.Fatal(err)
	}
	for name, kept := range map[string]bool{"cache": true, "prewarm": false, "foreign": true} {
		err := cl.Get(ctx, types.NamespacedName{Name: name, Namespace: "rlark-system"}, &appsv1.Deployment{})
		if kept != (err == nil) {
			t.Fatalf("%s: kept = %v, err = %v", name, kept, err)
		}
	}
}

type failOnceDeleteClient struct {
	client.Client
	fail bool
}

type relabelBeforeDeleteClient struct {
	client.Client
	once bool
}

func (c *relabelBeforeDeleteClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if !c.once {
		c.once = true
		var current corev1.ConfigMap
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), &current); err != nil {
			return err
		}
		current.Labels["rlark.io/addon-uid"] = "replacement"
		if err := c.Update(ctx, &current); err != nil {
			return err
		}
	}
	return c.Client.Delete(ctx, obj, opts...)
}

func TestCleanupDoesNotDeleteRelabelledResource(t *testing.T) {
	ctx := context.Background()
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	resource := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "owned", Namespace: "rlark-system", UID: "object-uid", Labels: map[string]string{"rlark.io/addon-name": "a", "rlark.io/addon-uid": "uid"}}}
	cl := &relabelBeforeDeleteClient{Client: fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(resource).Build()}
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	if err := r.cleanupAddon(ctx, addon); err == nil {
		t.Fatal("stale delete succeeded after ownership changed")
	}
	var got corev1.ConfigMap
	if err := cl.Get(ctx, client.ObjectKeyFromObject(resource), &got); err != nil {
		t.Fatalf("relabelled resource was deleted: %v", err)
	}
	if got.Labels["rlark.io/addon-uid"] != "replacement" {
		t.Fatal("replacement ownership lost")
	}
	if err := r.cleanupAddon(ctx, addon); err != nil {
		t.Fatalf("retry after relabel: %v", err)
	}
}

func (c *failOnceDeleteClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if c.fail {
		c.fail = false
		return errors.New("temporary delete failure")
	}
	return c.Client.Delete(ctx, obj, opts...)
}

func TestCleanupAddonRetriesDeleteFailure(t *testing.T) {
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	resource := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "owned", Namespace: "rlark-system", UID: "object-uid", Labels: map[string]string{"rlark.io/addon-name": "a", "rlark.io/addon-uid": "uid"}}}
	cl := &failOnceDeleteClient{Client: fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(resource).Build(), fail: true}
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: cl}}}
	if err := r.cleanupAddon(context.Background(), addon); err == nil || errors.Is(err, errAddonCleanupPending) {
		t.Fatalf("delete failure was not returned: %v", err)
	}
	if err := r.cleanupAddon(context.Background(), addon); !errors.Is(err, errAddonCleanupPending) {
		t.Fatalf("retry = %v, want pending", err)
	}
	if err := r.cleanupAddon(context.Background(), addon); err != nil {
		t.Fatalf("cleanup after deletion = %v", err)
	}
}

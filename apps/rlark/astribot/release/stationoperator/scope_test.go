package stationoperator

import (
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestStationOperatorBootstrapRejectsDelistedMemberBeforeReadingCredentials(t *testing.T) {
	member := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "rlinf.io/v1alpha1",
		"kind":       "Cluster",
		"metadata":   map[string]any{"name": "delisted-member"},
		"spec":       map[string]any{"delisted": true},
	}}
	inventory := fake.NewSimpleDynamicClient(runtime.NewScheme(), member)
	err := BootstrapMember(t.Context(), inventory, nil, "delisted-member", nil, release.Tree{})
	if err == nil || !strings.Contains(err.Error(), "active registered member") {
		t.Fatalf("expected rejection before reading credentials, got %v", err)
	}
}

func TestStationOperatorPreflightChecksOnlySelectedRegistrations(t *testing.T) {
	cluster := func(name, uid string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "rlinf.io/v1alpha1",
			"kind":       "Cluster",
			"metadata":   map[string]any{"name": name, "uid": uid},
		}}
	}
	inventory := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{stationresource.RLarkClusterGVR: "ClusterList"},
		cluster("selected", "uid-1"), cluster("excluded", "uid-2"), cluster("handed-back", "uid-3"))
	core := kubefake.NewSimpleClientset()
	check := func(wanted string) {
		t.Helper()
		if err := VerifyMembers(t.Context(), inventory, core); err == nil || !strings.Contains(err.Error(), wanted) {
			t.Fatalf("expected %q, got %v", wanted, err)
		}
	}
	check("read station operator scope")
	for range 2 {
		if err := SetScope(t.Context(), inventory, core, false, []string{"selected", "handed-back"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetScope(t.Context(), inventory, core, false, []string{"excluded"}); err == nil {
		t.Fatal("an existing immutable scope cannot be overwritten")
	}
	// Both are verified; one an administrator delists since is left out, one that is gone is not.
	check("cluster handed-back reader:")
	delisted := cluster("handed-back", "uid-3")
	delisted.Object["spec"] = map[string]any{"delisted": true}
	if _, err := inventory.Resource(stationresource.RLarkClusterGVR).Update(t.Context(), delisted, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("cluster selected reader:")
	if _, err := inventory.Resource(stationresource.RLarkClusterGVR).Update(t.Context(), cluster("selected", "uid-replacement"), metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("missing or replaced")
}

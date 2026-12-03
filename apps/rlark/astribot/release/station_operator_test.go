package release

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic/fake"
)

func TestStationOperatorBootstrapRejectsDelistedMemberBeforeReadingCredentials(t *testing.T) {
	member := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "rlinf.io/v1alpha1",
		"kind":       "Cluster",
		"metadata":   map[string]any{"name": "delisted-member"},
		"spec":       map[string]any{"delisted": true},
	}}
	inventory := fake.NewSimpleDynamicClient(runtime.NewScheme(), member)
	err := BootstrapStationOperatorMember(t.Context(), inventory, nil, "delisted-member", nil, Tree{})
	if err == nil || !strings.Contains(err.Error(), "active registered member") {
		t.Fatalf("expected rejection before reading credentials, got %v", err)
	}
}

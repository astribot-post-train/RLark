package typedobject

import (
	"testing"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
)

// An object that does not fit its type is an error, never a partly filled object that could be written back.
func TestAnObjectThatDoesNotFitItsTypeIsAnError(t *testing.T) {
	machines := v1alpha1.GroupVersion.WithResource("machines")
	stored := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "Machine", "metadata": map[string]any{"name": "lab-1", "namespace": "station-system"},
		"spec": map[string]any{"site": int64(7), "source": "Discovery"},
	}}
	client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{machines: "MachineList"}, stored)
	resource := client.Resource(machines).Namespace("station-system")
	if _, err := Get[v1alpha1.Machine](t.Context(), resource, "lab-1"); err == nil {
		t.Error("read a Machine whose site is a number")
	}
	if _, err := List[v1alpha1.Machine](t.Context(), resource, metav1.ListOptions{}); err == nil {
		t.Error("listed a Machine whose site is a number")
	}
}

func TestIndexByUsesTheLastOfAKey(t *testing.T) {
	joins := []v1alpha1.NodeOperation{
		{Spec: v1alpha1.NodeOperationSpec{NodeName: "node-a"}}, {Spec: v1alpha1.NodeOperationSpec{NodeName: "node-b"}},
		{Spec: v1alpha1.NodeOperationSpec{NodeName: "node-a"}, Status: v1alpha1.NodeOperationStatus{Stage: "Install"}},
	}
	got := IndexBy(joins, func(join *v1alpha1.NodeOperation) string { return join.Spec.NodeName })
	if len(got) != 2 || got["node-a"].Status.Stage != "Install" {
		t.Fatalf("index = %#v", got)
	}
}

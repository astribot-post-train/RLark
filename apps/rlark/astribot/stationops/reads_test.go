package stationops

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/rlinf/rlark/apps/rlark/astribot/objects"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
)

// partlyHungMembers answers for "live" only; another cluster's request ends with its context or its client's timeout.
type partlyHungMembers struct{ live kubernetes.Interface }

func (m partlyHungMembers) MemberClient(ctx context.Context, id string) (kubernetes.Interface, error) {
	if id == "live" {
		return m.live, nil
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
	}
	return nil, context.DeadlineExceeded
}

func TestHungMembersLeaveTheListOfTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var records []runtime.Object
		for _, name := range []string{"hung-1", "hung-2", "live"} {
			records = append(enrollments,
				&unstructured.Unstructured{Object: map[string]any{"apiVersion": "rlinf.io/v1alpha1", "kind": "Cluster",
					"metadata": map[string]any{"name": name, "uid": name + "-uid"}, "spec": map[string]any{"agentNamespace": "agent-" + name}}},
				&unstructured.Unstructured{Object: map[string]any{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NetworkEnrollment",
					"metadata": map[string]any{"name": "robot", "namespace": "agent-" + name},
					"spec":     map[string]any{"clusterID": name, "nodeUID": "robot-uid"}, "status": map[string]any{"phase": "Enrolled"}}})
		}
		scope, err := ScopeRecord(true, nil)
		if err != nil {
			t.Fatal(err)
		}
		node := robotNode("robot")
		node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
		reads := ReadRoutes{Targets: KubernetesTargets{
			Management: fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
				map[schema.GroupVersionResource]string{objects.ClusterGVR: "ClusterList", stationidentity.NetworkEnrollmentGVR: "NetworkEnrollmentList"}, records...),
			Members: partlyHungMembers{kubefake.NewSimpleClientset(node)},
			Scope:   kubefake.NewSimpleClientset(scope).CoreV1().ConfigMaps(ScopeNamespace),
		}}
		started := time.Now()
		views, err := reads.inventory(t.Context(), "")
		if waited := time.Since(started); err != nil || waited >= 10*time.Second {
			t.Fatalf("answered after %s, error %v", waited, err)
		}
		states := map[string]string{}
		for _, view := range views {
			states[view.Spec.ClusterID] = view.Status.Node.State
		}
		if len(states) != 3 || states["hung-1"] != "Offline" || states["hung-2"] != "Offline" || states["live"] != "Bound" {
			t.Fatalf("states: %v", states)
		}
	})
}

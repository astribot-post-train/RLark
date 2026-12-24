package stationops

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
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

// readsOf reads robot "robot" of each named cluster, whose agent namespace is agent-<name>.
func readsOf(t *testing.T, members MemberClients, clusters ...string) ReadRoutes {
	t.Helper()
	var records []runtime.Object
	for _, name := range clusters {
		records = append(records,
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
	return ReadRoutes{Targets: KubernetesTargets{
		Management: fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
			map[schema.GroupVersionResource]string{stationidentity.RLarkClusterGVR: "ClusterList", stationidentity.NetworkEnrollmentGVR: "NetworkEnrollmentList"}, records...),
		Members: members,
		Scope:   kubefake.NewSimpleClientset(scope).CoreV1().ConfigMaps(identity.StationOperatorNamespace),
	}}
}

func TestStationIsLookedUpByItsClusterOrAgentNamespace(t *testing.T) {
	reads := readsOf(t, partlyHungMembers{kubefake.NewSimpleClientset(robotNode("robot"))}, "live", "other")
	for query, found := range map[string]bool{
		"node_uid=robot-uid&cluster_id=live":                       true,
		"node_uid=robot-uid&namespace=agent-live":                  true,
		"node_uid=robot-uid&cluster_id=live&namespace=agent-live":  true,
		"node_uid=robot-uid&cluster_id=live&namespace=agent-other": false,
		"node_uid=robot-uid&namespace=agent-unknown":               false,
		"node_uid=robot-uid":                                       false,
		"node_uid=earlier-uid&cluster_id=live":                     false,
	} {
		request := httptest.NewRequest("GET", "/?"+query, nil)
		request.SetPathValue("name", "robot")
		station, err := reads.lookup(request)
		if found && (err != nil || station.ClusterID != "live" || station.Namespace != "agent-live" || station.Node == nil) {
			t.Errorf("%s: %+v, error %v", query, station.Target, err)
		}
		if !found && !errors.Is(err, ErrTarget) {
			t.Errorf("%s: error %v", query, err)
		}
	}
}

func TestHungMembersLeaveTheListOfTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		node := robotNode("robot")
		node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
		reads := readsOf(t, partlyHungMembers{kubefake.NewSimpleClientset(node)}, "hung-1", "hung-2", "live")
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

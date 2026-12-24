package controller

import (
	"context"
	"errors"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"testing"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func newManagementReader(objects ...client.Object) client.Client {
	scheme := runtime.NewScheme()
	_ = rlarkv1alpha1.AddToScheme(scheme)
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func readyManagementNode(namespace, name string) *rlarkv1alpha1.Node {
	return &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status: rlarkv1alpha1.NodeStatus{Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}}}
}

func TestManagementClusterResolverUsesAgentNamespaceAndRejectsDuplicates(t *testing.T) {
	cluster := &rlarkv1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"}, Spec: rlarkv1alpha1.ClusterSpec{AgentNamespace: "agent-a"}}
	resolver := ManagementClusterResolver{Reader: newManagementReader(cluster)}
	clusterID, err := resolver.ClusterOfNamespace(context.Background(), "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if clusterID != "cluster-a" {
		t.Fatalf("agent-a is of cluster %q", clusterID)
	}
	if _, err := resolver.ClusterOfNamespace(context.Background(), "unclaimed"); err == nil {
		t.Fatal("resolved an unclaimed namespace")
	}

	if namespace, err := resolver.Namespace(context.Background(), "cluster-a"); err != nil || namespace != "agent-a" {
		t.Fatalf("cluster-a has namespace %q, %v", namespace, err)
	}
	if _, err := resolver.Namespace(context.Background(), "cluster-b"); !errors.Is(err, ErrInvalidRegistration) {
		t.Fatalf("an unregistered cluster: %v", err)
	}

	duplicate := cluster.DeepCopy()
	duplicate.Name = "cluster-b"
	if _, err := (ManagementClusterResolver{Reader: newManagementReader(cluster, duplicate)}).ClusterOfNamespace(context.Background(), "agent-a"); err == nil {
		t.Fatal("accepted duplicate Cluster agentNamespace claims")
	}
}

func TestManagementNodeReadyUsesConditionAndScope(t *testing.T) {
	reader := newManagementReader(readyManagementNode("agent-a", "worker-a"))
	ready, err := managementNodeReady(context.Background(), reader, "agent-a", "worker-a")
	if err != nil || !ready {
		t.Fatalf("ready node returned %t, %v", ready, err)
	}
	ready, err = managementNodeReady(context.Background(), reader, "other-agent", "worker-a")
	if err != nil || ready {
		t.Fatalf("cross-namespace Node read returned %t, %v", ready, err)
	}
}

func TestJoinedNodeReadyIsOfTheNodesOwnRecord(t *testing.T) {
	ctx := context.Background()
	enrollment := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "ns"}, Spec: stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "cluster", NodeUID: "uid"},
		Status: stationv1alpha1.NetworkEnrollmentStatus{Node: &stationv1alpha1.NetworkEnrollmentNode{State: stationv1alpha1.NodeStateBound}}}
	c := tunnelFixture(t, enrollment, readyManagementNode("ns", "worker"))
	if ready, err := joinedNodeReady(ctx, c, "ns", "worker", "uid"); err != nil || !ready {
		t.Fatalf("matched: %v %v", ready, err)
	}
	// The record is still of the name's earlier Node, or of no node yet: waited for.
	if ready, err := joinedNodeReady(ctx, c, "ns", "worker", "other"); err != nil || ready {
		t.Fatalf("a record of the earlier Node: %v %v", ready, err)
	}
	if ready, err := joinedNodeReady(ctx, c, "other", "worker", "uid"); err != nil || ready {
		t.Fatalf("other namespace: %v %v", ready, err)
	}
	enrollment.Status.Node.State = stationv1alpha1.NodeStateConflict
	if err := c.Status().Update(ctx, enrollment); err != nil {
		t.Fatal(err)
	}
	if _, err := joinedNodeReady(ctx, c, "ns", "worker", "other"); !errors.Is(err, ErrNodeIdentityChanged) {
		t.Fatalf("a record in Conflict: %v", err)
	}
}

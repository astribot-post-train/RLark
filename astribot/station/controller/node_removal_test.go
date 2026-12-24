package controller

import (
	"context"
	"errors"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"testing"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type nodeMemberClients map[string]kubernetes.Interface

func (s nodeMemberClients) Client(_ context.Context, cluster string) (kubernetes.Interface, error) {
	client, exists := s[cluster]
	if !exists {
		return nil, errors.New("member cluster is unavailable")
	}
	return client, nil
}

func TestARemovalLogsInNowhere(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	_ = rlarkv1alpha1.AddToScheme(scheme)
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Name: "op", Namespace: testNamespace, UID: "op-uid", Generation: 1},
		Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster-a", NodeName: "n", NodeUID: "node-uid", RequestID: "request", RequestedBy: "admin"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(op).WithObjects(op).Build()
	stub := &nodeExecutorStub{done: true, uid: "node-uid"}
	want := []string{"Preflight", "PowerOff", "Drain", "RemovePeer", "Reset", "DeleteNode", "VerifyRemoval"}
	for range len(want) + 1 {
		r := &NodeOperationReconciler{Client: asStationController(t, c), Reader: c, Clusters: testRegistrations{testNamespace: "cluster-a"}, Executor: stub}
		if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(op)}); err != nil {
			t.Fatal(err)
		}
	}
	stored := &stationv1alpha1.NodeOperation{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(op), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Phase != "Succeeded" || len(stub.calls) != len(want) {
		t.Fatalf("phase %s, stages %v", stored.Status.Phase, stub.calls)
	}
	for i := range want {
		if stub.calls[i] != want[i] {
			t.Fatalf("stages %v, want %v", stub.calls, want)
		}
	}

	// The checks are the cluster's, whether the kubelet reports or not.
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "node-uid"},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown}}}}
	member := kubefake.NewSimpleClientset(node)
	executor := &NodeLifecycleExecutor{Members: nodeMemberClients{"cluster-a": member}, Reader: tunnelFixture(t)}
	if done, uid, err := executor.Execute(ctx, op, stageRemovable); !done || uid != "node-uid" || err != nil {
		t.Fatalf("a node that no longer reports: %v %q %v", done, uid, err)
	}
	node.Labels = map[string]string{"node-role.kubernetes.io/control-plane": ""}
	_, _ = member.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
	if _, _, err := executor.Execute(ctx, op, stageRemovable); !errors.Is(err, ErrNodeDrainBlocked) {
		t.Fatalf("a control plane: %v", err)
	}
}

func TestADrainOfANodeThatNoLongerReportsDeletesItsPods(t *testing.T) {
	ctx := context.Background()
	controller := true
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "node-uid"}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "jobs", Name: "trainer", UID: "p1", OwnerReferences: []metav1.OwnerReference{{Kind: "ReplicaSet", Name: "rs", UID: "rs", Controller: &controller}}},
		Spec: corev1.PodSpec{NodeName: "n"}}
	member := kubefake.NewSimpleClientset(node, pod)
	executor := &NodeLifecycleExecutor{Members: nodeMemberClients{"cluster-a": member}, Reader: tunnelFixture(t)}
	op := &stationv1alpha1.NodeOperation{Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster-a", NodeName: "n", NodeUID: "node-uid"}}
	if done, _, err := executor.Execute(ctx, op, stageDrain); !done || err != nil {
		t.Fatalf("drain: %v %v", done, err)
	}
	for _, action := range member.Actions() {
		if action.GetSubresource() == "eviction" {
			t.Fatal("a pod was evicted on a node no kubelet confirms evictions on")
		}
	}
	if left, _ := member.CoreV1().Pods("jobs").List(ctx, metav1.ListOptions{}); len(left.Items) != 0 {
		t.Fatalf("pods left: %d", len(left.Items))
	}
}

func TestForceDrainDeletesWhatNoKubeletWillStop(t *testing.T) {
	ctx := context.Background()
	controller := true
	owned := func(kind, name string) []metav1.OwnerReference {
		return []metav1.OwnerReference{{Kind: kind, Name: name, UID: types.UID(name), Controller: &controller}}
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n", UID: "node-uid"}}
	pods := []runtime.Object{node,
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "jobs", Name: "trainer", UID: "p1", OwnerReferences: owned("ReplicaSet", "trainer")},
			Spec: corev1.PodSpec{NodeName: "n", Volumes: []corev1.Volume{{Name: "shm", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "jobs", Name: "bare", UID: "p2"}, Spec: corev1.PodSpec{NodeName: "n"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "proxy", UID: "p3", OwnerReferences: owned("DaemonSet", "kube-proxy")}, Spec: corev1.PodSpec{NodeName: "n"}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "jobs", Name: "elsewhere", UID: "p4"}, Spec: corev1.PodSpec{NodeName: "other"}},
	}
	member := memberSelectingPods(pods...)
	// A pod its finalizers keep is still listed after its delete: the drain looks again.
	member.PrependReactor("delete", "pods", func(ktesting.Action) (bool, runtime.Object, error) { return true, nil, nil })
	if done, err := drainOnce(t, member, ForceDrainWorker); done || err != nil {
		t.Fatalf("kept pods: %v %v", done, err)
	}
	member.ReactionChain = member.ReactionChain[1:]
	// Deleted at once, they end the drain in the same pass.
	if done, err := drainOnce(t, member, ForceDrainWorker); !done || err != nil {
		t.Fatalf("first pass: %v %v", done, err)
	}
	left, _ := member.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	names := map[string]bool{}
	for _, pod := range left.Items {
		names[pod.Name] = true
	}
	if names["trainer"] || names["bare"] || !names["proxy"] || !names["elsewhere"] {
		t.Fatalf("pods left: %v", names)
	}
	cordoned, _ := member.CoreV1().Nodes().Get(ctx, "n", metav1.GetOptions{})
	if !cordoned.Spec.Unschedulable {
		t.Fatal("node was not cordoned")
	}
}

func tunnelFixture(t *testing.T, objects ...client.Object) client.WithWatch {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	_ = rlarkv1alpha1.AddToScheme(scheme)
	return fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&stationv1alpha1.NetworkEnrollment{}).WithObjects(objects...).Build()
}

func TestTunnelReleaseRetiresTheRecordForgetsTheMachinesKeyAndStopsTheNetworkPod(t *testing.T) {
	ctx := context.Background()
	other := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "s1u-02-x86"},
		Spec: stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "cluster-a", NodeUID: "other-uid"}}
	redeemed := metav1.Now()
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "s1u-01-x86"},
		Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "cluster-a", PublicKey: "key-of-the-machine", RedeemedAt: &redeemed, Serial: "1794925030610"}}
	enrollment := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "s1u-01-x86"},
		Spec:   stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "cluster-a", NodeUID: "node-uid"},
		Status: stationv1alpha1.NetworkEnrollmentStatus{Phase: stationv1alpha1.NetworkEnrollmentEnrolled}}
	network := &stationv1alpha1.SiteNetwork{ObjectMeta: metav1.ObjectMeta{Namespace: "station-system", Name: "default"}}
	c := tunnelFixture(t, other, admission, enrollment, network)
	// The node no longer reports: no kubelet stops its network pod.
	member := kubefake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "s1u-01-x86", UID: "node-uid", Labels: map[string]string{stationNetworkLabel: "enabled"}}},
		&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: stationSystemNamespace, Name: "station-agent-network-x", UID: "pod-uid", Labels: map[string]string{"app": "station-agent-network"}}, Spec: corev1.PodSpec{NodeName: "s1u-01-x86"}})
	executor := &NodeLifecycleExecutor{Reader: c, Management: asStationController(t, c), Members: nodeMemberClients{"cluster-a": member}, Network: types.NamespacedName{Namespace: "station-system", Name: "default"}}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster-a", NodeName: "s1u-01-x86", NodeUID: "node-uid"}}

	// Its pod was there, and its enrollment is still answered with a place in the tunnel.
	if done, err := executor.removePeer(ctx, op); done || err != nil {
		t.Fatalf("done before the pod went: %v %v", done, err)
	}
	if done, err := executor.removePeer(ctx, op); done || err != nil {
		t.Fatalf("done before the SiteNetwork let go: %v %v", done, err)
	}
	node, _ := member.CoreV1().Nodes().Get(ctx, "s1u-01-x86", metav1.GetOptions{})
	pods, _ := member.CoreV1().Pods(stationSystemNamespace).List(ctx, metav1.ListOptions{})
	if _, labelled := node.Labels[stationNetworkLabel]; labelled || len(pods.Items) != 0 {
		t.Fatalf("the node is still in the network DaemonSet: labels %v, pods %d", node.Labels, len(pods.Items))
	}
	stored, untouched := &stationv1alpha1.NetworkEnrollment{}, &stationv1alpha1.NetworkEnrollment{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(enrollment), stored)
	_ = c.Get(ctx, client.ObjectKeyFromObject(other), untouched)
	if !stored.Spec.Retired || untouched.Spec.Retired {
		t.Fatalf("retired: removed node %v, other node %v", stored.Spec.Retired, untouched.Spec.Retired)
	}
	forgotten := &stationv1alpha1.NodeAdmission{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(admission), forgotten)
	if forgotten.Spec.PublicKey != "" || forgotten.Spec.RedeemedAt != nil || forgotten.Spec.Serial != "1794925030610" || !AdmissionNodeRemoved(forgotten) {
		t.Fatalf("admission after removal: %+v %v", forgotten.Spec, forgotten.Annotations)
	}

	stored.Status.Phase = stationv1alpha1.NetworkEnrollmentRejected
	if err := c.Status().Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if done, err := executor.removePeer(ctx, op); !done || err != nil {
		t.Fatalf("after the SiteNetwork let go: %v %v", done, err)
	}
}

// The removal of an SSH join's node writes nothing unless the enrollment and the cluster both have that very Node, and
// leaves the admission a later join took over.
func TestTunnelReleaseAfterAnSSHJoinIsOfItsVeryNode(t *testing.T) {
	ctx := context.Background()
	enrollment := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "server"},
		Spec: stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "cluster-a", NodeUID: "node-uid"}}
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "server",
		Annotations: map[string]string{stationv1alpha1.SSHJoinUIDAnnotation: "join-1"}},
		Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "cluster-a", PublicKey: "key"}}
	for _, tc := range []struct {
		name, joinUID, nodeUID, memberUID string
		want                              error
		retired, keyKept                  bool
	}{
		{"its node", "join-1", "node-uid", "node-uid", nil, true, false},
		{"no node named", "join-1", "", "node-uid", ErrNodeIdentityChanged, false, true},
		{"another node enrolled", "join-1", "earlier-uid", "earlier-uid", ErrNodeIdentityChanged, false, true},
		{"another node in the cluster", "join-1", "node-uid", "later-uid", ErrNodeIdentityChanged, false, true},
		{"another join's admission", "join-0", "node-uid", "node-uid", nil, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tunnelFixture(t, enrollment.DeepCopy(), admission.DeepCopy())
			member := kubefake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "server", UID: types.UID(tc.memberUID)}})
			executor := &NodeLifecycleExecutor{Reader: c, Management: asStationController(t, c), Members: nodeMemberClients{"cluster-a": member}}
			op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, UID: "op-uid",
				Annotations: map[string]string{stationv1alpha1.SSHJoinUIDAnnotation: tc.joinUID}},
				Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster-a", NodeName: "server", NodeUID: tc.nodeUID}}
			if done, err := executor.removePeer(ctx, op); done != (tc.want == nil) || !errors.Is(err, tc.want) {
				t.Fatalf("done %v, error %v, want %v", done, err, tc.want)
			}
			record, admitted := &stationv1alpha1.NetworkEnrollment{}, &stationv1alpha1.NodeAdmission{}
			_ = c.Get(ctx, client.ObjectKeyFromObject(enrollment), record)
			_ = c.Get(ctx, client.ObjectKeyFromObject(admission), admitted)
			if record.Spec.Retired != tc.retired || (admitted.Spec.PublicKey != "") != tc.keyKept {
				t.Fatalf("retired %v, key %q", record.Spec.Retired, admitted.Spec.PublicKey)
			}
		})
	}
}

func TestTunnelReleaseLeavesANodeTheSiteNetworkDeclaresToItsAdministrator(t *testing.T) {
	network := &stationv1alpha1.SiteNetwork{ObjectMeta: metav1.ObjectMeta{Namespace: "station-system", Name: "default"},
		Spec: stationv1alpha1.SiteNetworkSpec{Nodes: []stationv1alpha1.SiteNetworkNode{{ClusterID: "cluster-a", NodeName: "hub", PublicKey: "key", Address: "10.254.240.1"}}}}
	c := tunnelFixture(t, network)
	executor := &NodeLifecycleExecutor{Reader: c, Management: asStationController(t, c), Network: types.NamespacedName{Namespace: "station-system", Name: "default"}}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster-a", NodeName: "hub", NodeUID: "node-uid"}}
	if err := executor.checkUndeclared(context.Background(), op); !errors.Is(err, ErrNodeDeclaredInSiteNetwork) {
		t.Fatalf("declared hub: %v", err)
	}
	op.Spec.NodeName = "leaf"
	if err := executor.checkUndeclared(context.Background(), op); err != nil {
		t.Fatalf("undeclared node: %v", err)
	}
}

func TestARemovedRobotIsAMachineToAdmitAgain(t *testing.T) {
	ctx := context.Background()
	// Admitted once (its request is still on it) and joined by that request's operation.
	machine := discoveredMachine(1, true)
	machine.Status.Phase, machine.Status.ClusterID, machine.Status.NodeName, machine.Status.Operation = stationv1alpha1.MachineJoined, "robots", "s1u-01-x86", "join-s1u-01-x86-1"
	joined := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "join-s1u-01-x86-1"},
		Spec:   stationv1alpha1.NodeOperationSpec{Action: "Join", ClusterID: "robots", NodeName: "s1u-01-x86", Admission: "s1u-01-x86", RequestedBy: "alice"},
		Status: stationv1alpha1.NodeOperationStatus{Phase: "Succeeded"}}
	machine.Status.Entry.HostKeyFingerprint = "SHA256:rotatedrotatedrotatedrotatedrotatedrotated"
	inspected := metav1.Now()
	machine.Status.InspectedAt, machine.Status.Serial = &inspected, "1794925030610"
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-01-x86", Annotations: map[string]string{RemovedNodeAnnotation: "old-uid"}},
		Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots", Serial: "1794925030610", NodeClass: "s1u"}}
	r, c, inspections := machineFixture(t, machine, admission, joined)
	// Removed while it could not be reached, it still holds the node it was.
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030610", NodeName: "s1u-01-x86", NodeHostKey: "SHA256:c"}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.Machine{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
		t.Fatal(err)
	}
	// Its request joined it already: spent, the machine waits to be admitted again.
	if stored.Status.Phase != stationv1alpha1.MachineDiscovered || stored.Status.Problem != "" || stored.Status.NodeName != "" || inspections.calls != 1 {
		t.Fatalf("machine after its node was removed: %+v (inspected %d times)", stored.Status, inspections.calls)
	}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	if stored.Status.Phase != stationv1alpha1.MachineDiscovered {
		t.Fatalf("the spent request admitted the machine again: %+v", stored.Status)
	}
	// Admitted again, it is the same node: the name bound to its serial.
	stored.Spec.Admit = &stationv1alpha1.MachineAdmit{ClusterID: "robots", RequestedBy: "alice", RequestedAt: metav1.Now()}
	stored.Generation = 2
	if err := c.Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030610", NodeName: "s1u-01-x86", NodeHostKey: "SHA256:c"}
	stored.Status.InspectedAt = nil
	if err := c.Status().Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Phase != stationv1alpha1.MachineAdmitted || stored.Status.NodeName != "s1u-01-x86" || stored.Status.Operation != "join-s1u-01-x86-2" {
		t.Fatalf("machine admitted again: %+v", stored.Status)
	}
}

// A name its cluster has no Node of is removed all the same: a join that never
// made a node could otherwise neither join nor be removed. The
// removal names no UID; its Preflight finds no Node, nothing in the cluster is
// touched, and what RLark keeps of the name goes: its record is retired, then
// deleted, and an admission no Machine names is cleared. A Node of the
// name found by the Preflight is the one removed.
func TestARemovalOfANameWithoutANodeClearsWhatRLarkKeepsOfIt(t *testing.T) {
	ctx := context.Background()
	member := kubefake.NewSimpleClientset()
	checked := 0
	stale := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "cailiang-desktop"},
		Spec: stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "cluster-a", NodeUID: "gone-uid"}}
	unfinished := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "cailiang-desktop", UID: "admission-uid"},
		Spec:   stationv1alpha1.NodeAdmissionSpec{ClusterID: "cluster-a", PublicKey: "key"},
		Status: stationv1alpha1.NodeAdmissionStatus{Phase: stationv1alpha1.NodeAdmissionRedeemed, Address: "10.254.240.8"}}
	machine := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "s1u-03-x86"},
		Spec:   stationv1alpha1.NodeAdmissionSpec{ClusterID: "cluster-a", PublicKey: "robot-key", Serial: "1423"},
		Status: stationv1alpha1.NodeAdmissionStatus{Phase: stationv1alpha1.NodeAdmissionRedeemed}}
	gone := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "s1u-01-x86"},
		Spec:   stationv1alpha1.NodeAdmissionSpec{ClusterID: "cluster-a", Serial: "1425"},
		Status: stationv1alpha1.NodeAdmissionStatus{Phase: stationv1alpha1.NodeAdmissionJoined, Address: "10.254.240.3"}}
	robot := &stationv1alpha1.Machine{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "lab-robot"},
		Status: stationv1alpha1.MachineStatus{ClusterID: "cluster-a", NodeName: "s1u-03-x86"}}
	c := tunnelFixture(t, stale, unfinished, machine, gone, robot, &stationv1alpha1.SiteNetwork{ObjectMeta: metav1.ObjectMeta{Namespace: "station-system", Name: "default"}})
	counted := interceptor.NewClient(c, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
			if _, network := object.(*stationv1alpha1.SiteNetwork); network {
				checked++
			}
			return c.Get(ctx, key, object, options...)
		},
	})
	executor := &NodeLifecycleExecutor{Members: nodeMemberClients{"cluster-a": member}, Reader: counted, Management: asStationController(t, c),
		Network: types.NamespacedName{Namespace: "station-system", Name: "default"}}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, UID: "op-uid"},
		Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster-a", NodeName: "cailiang-desktop"}}
	for _, stage := range []OperationStage{stageRemovable, stagePowerOff, stageDrain, stageRemovePeer, stageReset, stageDeleteNode} {
		if done, uid, err := executor.Execute(ctx, op, stage); !done || uid != "" || err != nil {
			t.Fatalf("%s of a name without a Node: %v %q %v", stage.Name, done, uid, err)
		}
	}
	stored := &stationv1alpha1.NetworkEnrollment{}
	if _ = c.Get(ctx, client.ObjectKeyFromObject(stale), stored); !stored.Spec.Retired {
		t.Fatal("the record of a name without a Node must be retired")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(unfinished), &stationv1alpha1.NodeAdmission{}); err == nil {
		t.Fatal("the admission that never made a node must be cleared")
	}
	if done, _, err := executor.Execute(ctx, op, stageVerifyRemoval); !done || err != nil {
		t.Fatalf("VerifyRemoval of a name without a Node: %v %v", done, err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(stale), stored); err == nil {
		t.Fatal("the record must go once the removal is verified")
	}
	if checked != 2 || // by Preflight and RemovePeer
		len(member.Actions()) != 3 {
		t.Fatalf("the cluster is only read: checks %d, actions %v", checked, member.Actions())
	}

	// The Node a removal by name finds is the one it goes on with.
	_, _ = member.CoreV1().Nodes().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "cailiang-desktop", UID: "found-uid"}}, metav1.CreateOptions{})
	if done, uid, err := executor.Execute(ctx, op, stageRemovable); !done || uid != "found-uid" || err != nil {
		t.Fatalf("a Node found by name: %v %q %v", done, uid, err)
	}
	op.Spec.NodeUID = ""

	// The admission of a node long gone that no Machine names any more goes too, whatever its stale status says.
	op.Spec.NodeName = "s1u-01-x86"
	if done, err := executor.removePeer(ctx, op); !done || err != nil {
		t.Fatalf("release of a name long gone: %v %v", done, err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(gone), &stationv1alpha1.NodeAdmission{}); err == nil {
		t.Fatal("the admission of a node long gone must be cleared")
	}

	// A discovered machine's admission stays, without the machine's key.
	op.Spec.NodeName = "s1u-03-x86"
	if done, err := executor.removePeer(ctx, op); !done || err != nil {
		t.Fatalf("release of a discovered machine without a Node: %v %v", done, err)
	}
	kept := &stationv1alpha1.NodeAdmission{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), kept); err != nil || kept.Spec.PublicKey != "" || kept.Annotations[RemovedNodeAnnotation] != "op-uid" {
		t.Fatalf("discovered machine's admission: %+v %v %v", kept.Spec, kept.Annotations, err)
	}
}

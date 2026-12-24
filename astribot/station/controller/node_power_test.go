package controller

import (
	"context"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"strings"
	"testing"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func powerFixture(t *testing.T, node *corev1.Node) (*NodeLifecycleExecutor, client.Client, *kubefake.Clientset, *stationv1alpha1.NodeOperation) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	_ = rlarkv1alpha1.AddToScheme(scheme)
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Name: "remove-s1u-03", Namespace: testNamespace},
		Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster-a", NodeName: node.Name, NodeUID: string(node.UID), RequestedBy: "alice"}}
	wanted := &rlarkv1alpha1.Node{}
	wanted.SetNamespace(testNamespace)
	wanted.SetName(node.Name)
	wanted.SetLabels(map[string]string{stationv1alpha1.RobotPowerLabel: "ready.1794729000000"})
	management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(op).WithObjects(op, wanted).Build()
	member := kubefake.NewSimpleClientset(node)
	at := time.Unix(1794830000, 0)
	return &NodeLifecycleExecutor{Members: nodeMemberClients{"cluster-a": member}, Management: asStationController(t, management), Now: func() time.Time { return at }}, management, member, op
}

func robotNode(state string, ready corev1.ConditionStatus, inUse string) *corev1.Node {
	// What uses the machine is no reason to keep it: RLark waits for no Run.
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "s1u-03-x86", UID: "node-uid", Labels: map[string]string{stationv1alpha1.RobotPowerStateLabel: state},
		Annotations: map[string]string{"rlark.io/in-use": inUse}},
		Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: ready}}}}
}

func TestARobotIsPoweredOffItsOwnWayBeforeItIsRemoved(t *testing.T) {
	ctx := context.Background()
	node := robotNode("ready", corev1.ConditionTrue, "fleet-station: the Station serves Run r1")
	executor, management, member, op := powerFixture(t, node)

	// Its wanted power is set to off, as the Gateway's robot-power API sets it; the robot is not off yet.
	if done, err := executor.powerOff(ctx, op); done || err != nil {
		t.Fatalf("first pass: %v %v", done, err)
	}
	wanted := &rlarkv1alpha1.Node{}
	_ = management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-03-x86"}, wanted)
	if record := wanted.Annotations[stationv1alpha1.RobotPowerSetAnnotation]; record != `{"at":"2026-11-16T11:53:20Z","by":"removal remove-s1u-03 (alice)","desired":"off"}` {
		t.Fatalf("the record of the press: %s", record)
	}
	if wanted.GetLabels()[stationv1alpha1.RobotPowerLabel] != "off.1794830000000" || !strings.Contains(wanted.GetAnnotations()[stationv1alpha1.RobotPowerSetAnnotation], `"by":"removal remove-s1u-03 (alice)"`) {
		t.Fatalf("wanted power: %v %v", wanted.GetLabels(), wanted.GetAnnotations())
	}
	// While the robot lowers itself nothing more is written; once it reads off the stage is done.
	if done, err := executor.powerOff(ctx, op); done || err != nil {
		t.Fatalf("while it lowers: %v %v", done, err)
	}
	node.Labels[stationv1alpha1.RobotPowerStateLabel] = "off"
	_, _ = member.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
	if done, err := executor.powerOff(ctx, op); !done || err != nil {
		t.Fatalf("off: %v %v", done, err)
	}
	stored := &stationv1alpha1.NodeOperation{}
	_ = management.Get(ctx, client.ObjectKeyFromObject(op), stored)
	if stored.Annotations[stationv1alpha1.PowerOffAnnotation] != "powered off" {
		t.Fatalf("the operation's record: %v", stored.Annotations)
	}
}

// The note a power off leaves on its removal is no other writer's: the stage is recorded in the same pass, also of a
// removal by the node's name, whose Node Preflight found.
func TestAPowerOffWithANoteIsRecordedAtOnce(t *testing.T) {
	ctx := context.Background()
	executor, management, _, op := powerFixture(t, robotNode("off", corev1.ConditionTrue, ""))
	found := op.Spec.NodeUID
	op.Spec.NodeUID = ""
	if err := management.Update(ctx, op); err != nil {
		t.Fatal(err)
	}
	op.Status = stationv1alpha1.NodeOperationStatus{Phase: "Running", Stage: stageRemovable.Name, NodeUID: found}
	if err := management.Status().Update(ctx, op); err != nil {
		t.Fatal(err)
	}
	r := &NodeOperationReconciler{Client: management, Reader: management, Clusters: testRegistrations{testNamespace: "cluster-a"}, Executor: executor}
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(op)}); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.NodeOperation{}
	_ = management.Get(ctx, client.ObjectKeyFromObject(op), stored)
	if stored.Status.Stage != stagePowerOff.Name || stored.Annotations[stationv1alpha1.PowerOffAnnotation] != "powered off" {
		t.Fatalf("stage %s, note %v", stored.Status.Stage, stored.Annotations)
	}
}

func TestARobotWantedOffBeforeIsPressedOffAgainByItsRemoval(t *testing.T) {
	// It may have been started at the vendor's page since: only a new press lowers it again.
	ctx := context.Background()
	executor, management, _, op := powerFixture(t, robotNode("ready", corev1.ConditionTrue, ""))
	wanted := &rlarkv1alpha1.Node{}
	_ = management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-03-x86"}, wanted)
	wanted.SetLabels(map[string]string{stationv1alpha1.RobotPowerLabel: "off.1794729000000"})
	_ = management.Update(ctx, wanted)
	if done, err := executor.powerOff(ctx, op); done || err != nil {
		t.Fatalf("%v %v", done, err)
	}
	_ = management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-03-x86"}, wanted)
	if wanted.GetLabels()[stationv1alpha1.RobotPowerLabel] != "off.1794830000000" {
		t.Fatalf("wanted power: %v", wanted.GetLabels())
	}
}

func TestAnUnreachableRobotIsRemovedWithANote(t *testing.T) {
	ctx := context.Background()
	executor, management, _, op := powerFixture(t, robotNode("ready", corev1.ConditionUnknown, ""))
	if done, err := executor.powerOff(ctx, op); !done || err != nil {
		t.Fatalf("%v %v", done, err)
	}
	stored := &stationv1alpha1.NodeOperation{}
	_ = management.Get(ctx, client.ObjectKeyFromObject(op), stored)
	if !strings.Contains(stored.Annotations[stationv1alpha1.PowerOffAnnotation], "no longer reports") {
		t.Fatalf("the operation's record: %v", stored.Annotations)
	}
}

func TestANodeThatIsNoRobotHasNoPowerToTurnOff(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "nb260706069", UID: "node-uid"}}
	executor, _, _, op := powerFixture(t, node)
	if done, err := executor.powerOff(context.Background(), op); !done || err != nil {
		t.Fatalf("%v %v", done, err)
	}
}

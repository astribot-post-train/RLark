package controller

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type nodeExecutorStub struct {
	calls []string
	done  bool
	uid   string
	err   error
}

func (s *nodeExecutorStub) run(stage string) stageRun {
	return func(*NodeLifecycleExecutor, context.Context, *stationv1alpha1.NodeOperation) (bool, string, error) {
		s.calls = append(s.calls, stage)
		return s.done, s.uid, s.err
	}
}

// stubStages has every stage of every operation run what run answers for its name, until the test ends.
func stubStages(t *testing.T, run func(stage string) stageRun) {
	t.Helper()
	real := stagesOfKind
	t.Cleanup(func() { stagesOfKind = real })
	stagesOfKind = map[operationKind][]OperationStage{}
	for kind, stages := range real {
		for _, stage := range stages {
			stagesOfKind[kind] = append(stagesOfKind[kind], OperationStage{stage.Name, run(stage.Name)})
		}
	}
}

const installerStages = "Preflight Uplink Push Install VerifyNode VerifyRLark VerifyAddons RotateEntryHostKey"

func TestRejoinUsesOnlyIdentityRecoveryStages(t *testing.T) {
	rejoin := &stationv1alpha1.NodeOperation{Spec: stationv1alpha1.NodeOperationSpec{Action: "Join", RequestID: "rejoin-request-1", NodeUID: "node-uid"}}
	stages := stageNames(kindOf(rejoin))
	want := []string{"Preflight", "VerifyNode", "VerifyRLark"}
	if strings.Join(stages, " ") != strings.Join(want, " ") {
		t.Fatalf("rejoin stages=%v want=%v", stages, want)
	}
	ordinary := &stationv1alpha1.NodeOperation{Spec: stationv1alpha1.NodeOperationSpec{Action: "Join", RequestID: "machine-1"}}
	stages = stageNames(kindOf(ordinary))
	if strings.Join(stages, " ") != installerStages {
		t.Fatalf("ordinary Join stage sequence changed: %v", stages)
	}
}

func TestNodeOperationFailureIsTerminalUntilANewOperation(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Name: "op", Namespace: testNamespace, UID: "op-uid", Generation: 1}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Join", ClusterID: "cluster-a", RequestID: "request", RequestedBy: "admin"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(op).WithObjects(op).Build()
	stub := &nodeExecutorStub{done: true}
	stubStages(t, stub.run)
	newReconciler := func() *NodeOperationReconciler {
		r := &NodeOperationReconciler{Client: asStationController(t, c), Reader: c, Clusters: testRegistrations{testNamespace: "cluster-a"}}
		return r
	}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: testNamespace, Name: "op"}}
	if _, err := newReconciler().Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	// A write that lost to another writer is read again, not the end of the operation.
	stub.err = fmt.Errorf("retire NetworkEnrollment: %w", apierrors.NewConflict(schema.GroupResource{Resource: "networkenrollments"}, "worker", errors.New("modified")))
	if result, err := newReconciler().Reconcile(ctx, req); err != nil || result.RequeueAfter == 0 {
		t.Fatalf("a conflict: %+v %v", result, err)
	}
	stub.err = errors.New("executor unavailable")
	if _, err := newReconciler().Reconcile(ctx, req); err == nil {
		t.Fatal("expected error")
	}
	stored := &stationv1alpha1.NodeOperation{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(op), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Stage != "Preflight" {
		t.Fatalf("failure advanced stage: %+v", stored.Status)
	}
	if stored.Status.Phase != "Blocked" || len(stored.Status.Conditions) != 1 || stored.Status.Conditions[0].Reason != "StageFailed" {
		t.Fatalf("failure not recorded: %+v", stored.Status)
	}
	// A blocked operation is terminal: a later reconcile must not retry its
	// stage, or a second removal could race the same machine.
	stub.err = nil
	stub.uid = "node-uid"
	calls := len(stub.calls)
	for i := 0; i < 3; i++ {
		if _, err := newReconciler().Reconcile(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if len(stub.calls) != calls {
		t.Fatalf("a blocked operation was retried: %v", stub.calls)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(op), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Phase != "Blocked" {
		t.Fatalf("blocked operation changed phase: %+v", stored.Status)
	}

	// The administrator's retry is a new operation with a new request ID.
	op2 := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Name: "op-2", Namespace: testNamespace, UID: "op-uid-2", Generation: 1}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Join", ClusterID: "cluster-a", RequestID: "request-2", RequestedBy: "admin"}}
	if err := c.Create(ctx, op2); err != nil {
		t.Fatal(err)
	}
	req2 := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: testNamespace, Name: "op-2"}}
	for i := 0; i < 20; i++ {
		if _, err := newReconciler().Reconcile(ctx, req2); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(op2), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Phase != "Succeeded" || stored.Status.CompletedAt == nil {
		t.Fatalf("not complete: %+v", stored.Status)
	}
	if strings.Join(stub.calls, " ") != "Preflight Uplink Uplink "+installerStages {
		t.Fatalf("unexpected calls: %v", stub.calls)
	}
}

// A request to the member API that is lost does not end a join whose machine is installed already; an API that stays
// away does, and so does an answer that refuses.
func TestAVerificationLooksAgainWhileTheMemberAPIDoesNotAnswer(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Name: "op", Namespace: testNamespace, UID: "op-uid", Generation: 1},
		Spec:   stationv1alpha1.NodeOperationSpec{Action: "Join", ClusterID: "cluster-a", RequestID: "request", RequestedBy: "admin", Holder: stationv1alpha1.RobotHeldRLark},
		Status: stationv1alpha1.NodeOperationStatus{Phase: "Running", Stage: stageInstall.Name}}
	timedOut := fmt.Errorf("read member node: %w", &net.DNSError{IsTimeout: true, Name: "member.example"})
	reconcileWith := func(t *testing.T, stub *nodeExecutorStub) (*NodeOperationReconciler, func() (reconcile.Result, error), func() stationv1alpha1.NodeOperationStatus) {
		stubStages(t, stub.run)
		c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(op).WithObjects(op.DeepCopy()).Build()
		r := &NodeOperationReconciler{Client: asStationController(t, c), Reader: c, Clusters: testRegistrations{testNamespace: "cluster-a"}}
		pass := func() (reconcile.Result, error) {
			return r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(op)})
		}
		status := func() stationv1alpha1.NodeOperationStatus {
			stored := &stationv1alpha1.NodeOperation{}
			if err := c.Get(ctx, client.ObjectKeyFromObject(op), stored); err != nil {
				t.Fatal(err)
			}
			return stored.Status
		}
		return r, pass, status
	}

	for _, lost := range []error{timedOut, context.DeadlineExceeded, apierrors.NewServiceUnavailable("starting"), apierrors.NewInternalError(errors.New("etcd"))} {
		stub := &nodeExecutorStub{err: lost}
		_, pass, status := reconcileWith(t, stub)
		if result, err := pass(); err != nil || result.RequeueAfter != handoverPoll || status().Phase != "Running" {
			t.Fatalf("%v: %+v %v, phase %s", lost, result, err, status().Phase)
		}
		stub.err, stub.done, stub.uid = nil, true, "node-uid"
		if _, err := pass(); err != nil || status().Stage != stageVerifyNode.Name {
			t.Fatalf("the API answers again after %v: %v, stage %s", lost, err, status().Stage)
		}
	}

	r, pass, status := reconcileWith(t, &nodeExecutorStub{err: timedOut})
	r.unanswered.Store(op.UID, time.Now().Add(-verifyPatience))
	if _, err := pass(); err == nil || status().Phase != "Blocked" || status().Conditions[0].Reason != "MemberClusterUnreachable" {
		t.Fatalf("an API that stays away: %v %+v", err, status())
	}

	for _, refusal := range []error{ErrNodeIdentityChanged, apierrors.NewForbidden(schema.GroupResource{Resource: "nodes"}, "n", errors.New("no"))} {
		_, pass, status := reconcileWith(t, &nodeExecutorStub{err: refusal})
		if _, err := pass(); err == nil || status().Phase != "Blocked" {
			t.Fatalf("a refusal is no silence: %v, phase %s", err, status().Phase)
		}
	}
}

func TestNodeOperationRejectsWrongCluster(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = stationv1alpha1.AddToScheme(scheme)
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Name: "op", Namespace: testNamespace, UID: "op-uid"}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "other", NodeUID: "old"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(op).WithObjects(op).Build()
	stub := &nodeExecutorStub{done: true, uid: "new"}
	stubStages(t, stub.run)
	r := &NodeOperationReconciler{Client: asStationController(t, c), Reader: c, Clusters: testRegistrations{testNamespace: "cluster-a"}}
	req := reconcile.Request{NamespacedName: types.NamespacedName{Namespace: testNamespace, Name: "op"}}
	if _, err := r.Reconcile(ctx, req); !errors.Is(err, ErrInvalidRegistration) || len(stub.calls) != 0 {
		t.Fatalf("cluster validation: %v, %v", err, stub.calls)
	}
}

func TestNodeOperationFailureConditionsAreStableAndDoNotExposeInternalErrors(t *testing.T) {
	for _, tc := range []struct {
		stage  string
		err    error
		reason string
	}{
		{stage: "Drain", err: ErrNodeIdentityChanged, reason: "NodeIdentityChanged"},
		{stage: "Drain", err: fmt.Errorf("%w: pod default/standalone has no verified controller or UID", ErrNodeDrainBlocked), reason: "DrainBlocked"},
		{stage: "Drain", err: ErrNodeStageUnavailable, reason: "PrerequisiteUnavailable"},
		{stage: "Preflight", err: ErrRejoinStateUnavailable, reason: "RejoinStateUnavailable"},
		{stage: "Drain", err: errors.New("remote output includes sensitive internal detail"), reason: "StageFailed"},
		// A removal stage waits on the member API; a timeout there is an
		// unreachable cluster, not an unexplained stage failure.
		{stage: "Reset", err: context.DeadlineExceeded, reason: "MemberClusterUnreachable"},
		{stage: "DeleteNode", err: &net.DNSError{IsTimeout: true, Name: "member.example"}, reason: "MemberClusterUnreachable"},
		// An installer stage uses SSH; the same context error is not a
		// member-cluster diagnosis.
		{stage: "agent", err: context.DeadlineExceeded, reason: "StageFailed"},
	} {
		reason, message := nodeOperationFailureCondition(tc.stage, tc.err)
		if reason != tc.reason || strings.Contains(message, "sensitive internal detail") {
			t.Fatalf("stage=%q reason=%q message=%q", tc.stage, reason, message)
		}
		if tc.reason == "DrainBlocked" && !strings.Contains(message, "default/standalone") {
			t.Fatalf("the message does not name the pod: %q", message)
		}
		if tc.reason == "MemberClusterUnreachable" && !strings.Contains(message, "member cluster API") {
			t.Fatalf("member-cluster message does not name the cause: %q", message)
		}
	}
}

func TestEachStageMovesTheTimeOfTheOperationsProgress(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	first := metav1.Now().Add(-time.Hour)
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Name: "op", Namespace: testNamespace, Generation: 1},
		Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster-a", RequestID: "request", RequestedBy: "admin"},
		Status: stationv1alpha1.NodeOperationStatus{Phase: "Running", Stage: "Preflight", Conditions: []metav1.Condition{
			{Type: "Progressing", Status: metav1.ConditionTrue, Reason: "StageCompleted", LastTransitionTime: metav1.NewTime(first)}}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(op).WithObjects(op).Build()
	r := &NodeOperationReconciler{Client: asStationController(t, c), Reader: c, Clusters: testRegistrations{testNamespace: "cluster-a"}}
	stubStages(t, (&nodeExecutorStub{done: true}).run)
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(op)}); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.NodeOperation{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(op), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Stage != "PowerOff" || time.Since(stored.Status.Conditions[0].LastTransitionTime.Time) > time.Minute {
		t.Fatalf("stage %s, progress of %s", stored.Status.Stage, stored.Status.Conditions[0].LastTransitionTime)
	}
}

func TestAStageThatWritesToItsOperationIsRecorded(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Name: "op", Namespace: testNamespace, UID: "op-uid", Generation: 1}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Join", ClusterID: "cluster-a", RequestID: "request", RequestedBy: "admin"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(op).WithObjects(op).Build()
	r := &NodeOperationReconciler{Client: asStationController(t, c), Reader: c, Clusters: testRegistrations{testNamespace: "cluster-a"}}
	// As Resume does.
	stubStages(t, func(stage string) stageRun {
		return func(_ *NodeLifecycleExecutor, ctx context.Context, op *stationv1alpha1.NodeOperation) (bool, string, error) {
			return true, "", r.Client.Patch(ctx, op, client.RawPatch(types.MergePatchType, []byte(`{"metadata":{"annotations":{"said":"`+stage+`"}}}`)))
		}
	})
	if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: testNamespace, Name: "op"}}); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.NodeOperation{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(op), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Stage != "Preflight" || stored.Annotations["said"] != "Preflight" {
		t.Fatalf("stage %q, said %q", stored.Status.Stage, stored.Annotations["said"])
	}
}

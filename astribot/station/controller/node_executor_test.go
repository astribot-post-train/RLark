package controller

import (
	"context"
	"errors"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"testing"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type memberClientStub struct {
	client  kubernetes.Interface
	cluster string
}

func (s *memberClientStub) Client(_ context.Context, cluster string) (kubernetes.Interface, error) {
	s.cluster = cluster
	return s.client, nil
}

// countingReads counts the records read one by one.
func countingReads(management client.WithWatch, reads *int) client.Client {
	return interceptor.NewClient(management, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, object client.Object, options ...client.GetOption) error {
			*reads++
			return c.Get(ctx, key, object, options...)
		},
	})
}

func TestNodeLifecycleExecutorDrain(t *testing.T) {
	member := &memberClientStub{client: fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "uid"}})}
	executor := &NodeLifecycleExecutor{Members: member, Reader: tunnelFixture(t)}
	op := &stationv1alpha1.NodeOperation{Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster", NodeName: "worker", NodeUID: "uid"}}
	done, uid, err := executor.Execute(context.Background(), op, stageDrain)
	if err != nil || !done || uid != "uid" || member.cluster != "cluster" {
		t.Fatalf("drain: %v %q %v", done, uid, err)
	}
}

func TestNodeLifecycleExecutorVerifyJoinedNode(t *testing.T) {
	ctx := context.Background()
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "uid"}}
	member := &memberClientStub{client: fake.NewSimpleClientset(node)}
	executor := &NodeLifecycleExecutor{Members: member}
	op := &stationv1alpha1.NodeOperation{Spec: stationv1alpha1.NodeOperationSpec{Action: "Join", ClusterID: "cluster", NodeName: "worker"}, Status: stationv1alpha1.NodeOperationStatus{NodeUID: "uid"}}
	if done, _, err := executor.Execute(ctx, op, stageVerifyNode); err != nil || done {
		t.Fatalf("unready: %v %v", done, err)
	}
	node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	if _, err := member.client.CoreV1().Nodes().UpdateStatus(ctx, node, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if done, _, err := executor.Execute(ctx, op, stageVerifyNode); err != nil || !done {
		t.Fatalf("ready: %v %v", done, err)
	}
	op.Status.NodeUID = "old"
	if _, _, err := executor.Execute(ctx, op, stageVerifyNode); !errors.Is(err, ErrNodeIdentityChanged) {
		t.Fatalf("replaced: %v", err)
	}
}

func TestNodeLifecycleExecutorVerifyRLarkRequiresCurrentNodeIdentity(t *testing.T) {
	ctx := context.Background()
	member := &memberClientStub{client: fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "uid", Labels: map[string]string{"rlark.io/enabled": "true", "rlark.io/containerd": "containerd", "rlark.io/cluster-id": "cluster"}}})}
	listed := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "agent"}}
	management := tunnelFixture(t, listed, &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "agent"},
		Spec:   stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "cluster", NodeUID: "uid"},
		Status: stationv1alpha1.NetworkEnrollmentStatus{Node: &stationv1alpha1.NetworkEnrollmentNode{State: stationv1alpha1.NodeStateBound}}})
	reads := 0
	executor := &NodeLifecycleExecutor{Members: member, Reader: countingReads(management, &reads)}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: "agent"}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Join", ClusterID: "cluster", NodeName: "worker"}, Status: stationv1alpha1.NodeOperationStatus{NodeUID: "uid"}}
	if done, _, err := executor.Execute(ctx, op, stageVerifyRLark); err != nil || done || reads == 0 {
		t.Fatalf("pending: done=%v err=%v reads=%d", done, err, reads)
	}
	listed.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}
	if err := management.Update(ctx, listed); err != nil {
		t.Fatal(err)
	}
	if done, uid, err := executor.Execute(ctx, op, stageVerifyRLark); err != nil || !done || uid != "uid" {
		t.Fatalf("ready: done=%v uid=%q err=%v", done, uid, err)
	}
	op.Status.NodeUID = "old"
	reads = 0
	if _, _, err := executor.Execute(ctx, op, stageVerifyRLark); !errors.Is(err, ErrNodeIdentityChanged) || reads != 0 {
		t.Fatalf("replaced: %v", err)
	}
}

func TestNodeLifecycleExecutorDeleteWaitsAndRejectsReplacement(t *testing.T) {
	ctx := context.Background()
	clientset := fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "uid"}})
	member := &memberClientStub{client: clientset}
	listed := &rlarkv1alpha1.Node{}
	listed.SetNamespace(testNamespace)
	listed.SetName("worker")
	listed.SetUID("management-original")
	listed.SetFinalizers([]string{"rlinf.io/node"})
	listed.Status.KubernetesNodeUID = "uid"
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	_ = rlarkv1alpha1.AddToScheme(scheme)
	management := ctrlfake.NewClientBuilder().WithScheme(scheme).WithObjects(listed).Build()
	executor := &NodeLifecycleExecutor{Members: member, Management: asStationController(t, management)}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster", NodeName: "worker", NodeUID: "uid"}}
	// A member Node its finalizers keep is waited for.
	clientset.PrependReactor("delete", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, nil })
	if done, _, err := executor.Execute(ctx, op, stageDeleteNode); err != nil || done {
		t.Fatalf("delete must wait: done=%v err=%v", done, err)
	}
	clientset.ReactionChain = clientset.ReactionChain[1:]
	// The member Node is gone; the management plane's Node of it goes after it, and its finalizers are waited for too.
	if done, _, err := executor.Execute(ctx, op, stageDeleteNode); err != nil || done {
		t.Fatalf("the management plane's Node: done=%v err=%v", done, err)
	}
	kept := listed.DeepCopy()
	if err := management.Get(ctx, client.ObjectKeyFromObject(listed), kept); err != nil || kept.GetDeletionTimestamp() == nil {
		t.Fatalf("the management plane's Node was not deleted: %v", err)
	}
	kept.SetFinalizers(nil)
	if err := management.Update(ctx, kept); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []OperationStage{stageDeleteNode, stageVerifyRemoval} {
		if done, _, err := executor.Execute(ctx, op, stage); err != nil || !done {
			t.Fatalf("%s of a deleted node: done=%v err=%v", stage.Name, done, err)
		}
	}
	if _, err := member.client.CoreV1().Nodes().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "new"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []OperationStage{stageRemovable, stageDeleteNode, stageVerifyRemoval} {
		if _, _, err := executor.Execute(ctx, op, stage); !errors.Is(err, ErrNodeIdentityChanged) {
			t.Fatalf("replacement at %s: %v", stage.Name, err)
		}
	}
}

func TestDeleteNodeOfNodesWithoutFinalizersEndsInOnePass(t *testing.T) {
	ctx := context.Background()
	member := &memberClientStub{client: fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "uid"}})}
	listed := &rlarkv1alpha1.Node{}
	listed.SetNamespace(testNamespace)
	listed.SetName("worker")
	listed.Status.KubernetesNodeUID = "uid"
	management := ctrlfake.NewClientBuilder().WithScheme(rlarkScheme()).WithObjects(listed).Build()
	executor := &NodeLifecycleExecutor{Members: member, Management: asStationController(t, management)}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster", NodeName: "worker", NodeUID: "uid"}}
	if done, uid, err := executor.Execute(ctx, op, stageDeleteNode); err != nil || !done || uid != "uid" {
		t.Fatalf("one pass: done=%v uid=%q err=%v", done, uid, err)
	}
	if _, err := member.client.CoreV1().Nodes().Get(ctx, "worker", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the member Node: %v", err)
	}
	if err := management.Get(ctx, client.ObjectKeyFromObject(listed), listed.DeepCopy()); !apierrors.IsNotFound(err) {
		t.Fatalf("the management plane's Node: %v", err)
	}
}

func TestAReturnedRobotsNodeMadeAgainBeforeItsStatusGoes(t *testing.T) {
	ctx := context.Background()
	member := &memberClientStub{client: fake.NewSimpleClientset()}
	echo := &rlarkv1alpha1.Node{}
	echo.SetNamespace(testNamespace)
	echo.SetName("worker")
	echo.SetUID("made-again")
	management := ctrlfake.NewClientBuilder().WithScheme(rlarkScheme()).WithObjects(echo).Build()
	executor := &NodeLifecycleExecutor{Members: member, Management: asStationController(t, management)}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace},
		Spec: stationv1alpha1.NodeOperationSpec{Action: "Return", ClusterID: "cluster", NodeName: "worker", NodeUID: "uid"}}
	if done, _, err := executor.Execute(ctx, op, stageDeleteNode); err != nil || !done {
		t.Fatalf("return: done=%v err=%v", done, err)
	}
	if err := management.Get(ctx, client.ObjectKeyFromObject(echo), echo.DeepCopy()); !apierrors.IsNotFound(err) {
		t.Fatalf("the Node made again: %v", err)
	}
	// Removing a node keeps a Node no agent has reported yet: it may be a replacement's.
	management = ctrlfake.NewClientBuilder().WithScheme(rlarkScheme()).WithObjects(echo).Build()
	executor.Management = management
	op.Spec.Action = "Remove"
	if _, _, err := executor.Execute(ctx, op, stageDeleteNode); !errors.Is(err, ErrNodeIdentityChanged) {
		t.Fatalf("remove: %v", err)
	}
}

func TestDeleteNodeReadsAgainWhenTheAgentWroteTheNodeMeanwhile(t *testing.T) {
	ctx := context.Background()
	listed := &rlarkv1alpha1.Node{}
	listed.SetNamespace(testNamespace)
	listed.SetName("worker")
	listed.Status.KubernetesNodeUID = "uid"
	written := false
	management := ctrlfake.NewClientBuilder().WithScheme(rlarkScheme()).WithObjects(listed).WithInterceptorFuncs(interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if !written {
				written = true
				return apierrors.NewConflict(schema.GroupResource{Resource: "nodes"}, obj.GetName(), errors.New("written meanwhile"))
			}
			return c.Delete(ctx, obj, opts...)
		},
	}).Build()
	executor := &NodeLifecycleExecutor{Members: &memberClientStub{client: fake.NewSimpleClientset()}, Management: asStationController(t, management)}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace},
		Spec: stationv1alpha1.NodeOperationSpec{Action: "Return", ClusterID: "cluster", NodeName: "worker", NodeUID: "uid"}}
	if done, _, err := executor.Execute(ctx, op, stageDeleteNode); !apierrors.IsConflict(err) || done {
		t.Fatalf("a conflict, which the operation reads again after: done=%v err=%v", done, err)
	}
	if done, _, err := executor.Execute(ctx, op, stageDeleteNode); err != nil || !done {
		t.Fatalf("then deleted: done=%v err=%v", done, err)
	}
}

func TestUIDBoundRemovalKeepsReplacementManagementRecords(t *testing.T) {
	for _, record := range []string{"management Node", "NetworkEnrollment"} {
		t.Run(record, func(t *testing.T) {
			ctx := context.Background()
			member := &memberClientStub{client: fake.NewSimpleClientset()}
			scheme := runtime.NewScheme()
			if err := stationv1alpha1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			_ = rlarkv1alpha1.AddToScheme(scheme)
			key := client.ObjectKey{Namespace: testNamespace, Name: "worker"}
			var replacement client.Object
			stage := stageDeleteNode
			if record == "management Node" {
				listed := &rlarkv1alpha1.Node{}
				listed.SetNamespace(key.Namespace)
				listed.SetName(key.Name)
				listed.SetUID("replacement-record")
				listed.Status.KubernetesNodeUID = "replacement-native"
				replacement = listed
			} else {
				stage = stageVerifyRemoval
				replacement = &stationv1alpha1.NetworkEnrollment{
					ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, UID: "replacement-record"},
					Spec:       stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "cluster", NodeUID: "replacement-native"},
				}
			}
			management := ctrlfake.NewClientBuilder().WithScheme(scheme).WithObjects(replacement).Build()
			executor := &NodeLifecycleExecutor{Members: member, Management: asStationController(t, management)}
			op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace},
				Spec: stationv1alpha1.NodeOperationSpec{Action: "Remove", ClusterID: "cluster", NodeName: "worker", NodeUID: "original-native"}}
			if _, _, err := executor.Execute(ctx, op, stage); !errors.Is(err, ErrNodeIdentityChanged) {
				t.Fatalf("replacement should block %s: %v", stage.Name, err)
			}
			if err := management.Get(ctx, key, replacement); err != nil || replacement.GetUID() != "replacement-record" {
				t.Fatalf("replacement was modified: %s %v", replacement.GetUID(), err)
			}
		})
	}
}

// rlarkScheme knows RLark's own kinds, as the management plane's client does.
func rlarkScheme() *runtime.Scheme {
	scheme := runtime.NewScheme()
	_ = rlarkv1alpha1.AddToScheme(scheme)
	return scheme
}

package node

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
)

// A management plane 30 ms away takes 4 s for 128 Nodes one after the other; they are changed together.
func TestNodesChangedTogetherReachTheClusterTogether(t *testing.T) {
	const count = 128
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = rlarkv1alpha1.AddToScheme(scheme)
	var wanted, there []client.Object
	for i := range count {
		name := fmt.Sprintf("robot-%d", i)
		wanted = append(wanted, &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "robots", Name: name, Labels: map[string]string{"rlark.io/robot-power": "ready.1"}}})
		there = append(there, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}})
	}
	stored := fake.NewClientBuilder().WithScheme(scheme).WithObjects(wanted...).Build()
	var lists atomic.Int32
	management := interceptor.NewClient(stored, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, object client.Object, opts ...client.GetOption) error {
			time.Sleep(30 * time.Millisecond)
			return c.Get(ctx, key, object, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			lists.Add(1)
			return c.List(ctx, list, opts...)
		},
	})
	var updated sync.WaitGroup
	updated.Add(count)
	local := interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).WithObjects(there...).Build(), interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, object client.Object, opts ...client.UpdateOption) error {
			defer updated.Done()
			return c.Update(ctx, object, opts...)
		},
	})
	nodes := NewNodeController(base.Controller{LocalKubeClient: local, ManagementClient: management, ManagementCachedClient: stored, PullMaxConcurrentReconciles: count})

	pull, err := controller.NewUnmanaged("node-pull", controller.Options{MaxConcurrentReconciles: nodes.PullMaxConcurrentReconciles, Reconciler: nodes.AsPullReconciler()})
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_ = pull.Watch(source.Func(func(_ context.Context, queue workqueue.TypedRateLimitingInterface[reconcile.Request]) error {
		for _, node := range wanted {
			queue.Add(reconcile.Request{NamespacedName: client.ObjectKeyFromObject(node)})
		}
		return nil
	}))
	go func() { _ = pull.Start(t.Context()) }()
	updated.Wait()
	if took := time.Since(began); took > time.Second || lists.Load() != 0 {
		t.Fatalf("the last of %d Nodes after %s, %d lists of the management plane", count, took, lists.Load())
	}
}

// Two Nodes of one Task are drained together: each reads the Task before the other's request is written.
func TestNodesOfOneTaskDrainedTogetherDoNotOverwriteEachOther(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = rlarkv1alpha1.AddToScheme(scheme)
	key := client.ObjectKey{Namespace: "cluster", Name: "task"}
	stored := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, UID: "task-uid"}}).Build()
	var read sync.WaitGroup
	read.Add(2)
	management := interceptor.NewClient(stored, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, object client.Object, patch client.Patch, opts ...client.PatchOption) error {
			read.Done()
			read.Wait()
			return c.Patch(ctx, object, patch, opts...)
		},
	})
	var pods []client.Object
	for _, name := range []string{"a", "b"} {
		pods = append(pods, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "runtime", Name: name, Annotations: map[string]string{
			kubernetesobjects.ManagementTaskNamespaceAnnotation: key.Namespace, kubernetesobjects.ManagementTaskNameAnnotation: key.Name,
			kubernetesobjects.ManagementTaskUIDAnnotation: "task-uid"}}, Spec: corev1.PodSpec{NodeName: name}})
	}
	local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pods...).
		WithIndex(&corev1.Pod{}, podNodeNameField, func(object client.Object) []string { return []string{object.(*corev1.Pod).Spec.NodeName} }).Build()
	drain := func(management client.Client, node string) error {
		r := &pullNodeReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local, ManagementClient: management}}}
		return r.recordDrainRequests(t.Context(), &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: node}}, &rlarkv1alpha1.NodeOperationRequest{ID: "drain-" + node})
	}
	failed := map[string]error{}
	var mu sync.Mutex
	var group sync.WaitGroup
	for _, node := range []string{"a", "b"} {
		group.Go(func() {
			err := drain(management, node)
			mu.Lock()
			defer mu.Unlock()
			failed[node] = err
		})
	}
	group.Wait()
	for node, err := range failed {
		if err == nil {
			continue
		}
		if !apierrors.IsConflict(errors.Unwrap(err)) {
			t.Fatal(err)
		}
		if err := drain(stored, node); err != nil { // the reconcile is tried again
			t.Fatal(err)
		}
	}
	var task rlarkv1alpha1.Task
	if err := stored.Get(t.Context(), key, &task); err != nil || len(task.Spec.DrainRequests) != 2 {
		t.Fatalf("%v, %v", task.Spec.DrainRequests, err)
	}
}

func TestTheRestartAskedForReachesTheNodeAndGoesWithIt(t *testing.T) {
	management := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
		"rlark.io/robot-restart": `{"id":"20"}`, "rlark.io/robot-claim-set": `{"holder":"run_a"}`}}}
	local := &corev1.Node{}
	if !pullManagementAnnotations(management, local) || local.Annotations["rlark.io/robot-restart"] != `{"id":"20"}` || len(local.Annotations) != 1 {
		t.Fatalf("the restart alone goes down: %v", local.Annotations)
	}
	if pullManagementAnnotations(management, local) {
		t.Fatal("an unchanged annotation was written again")
	}
	delete(management.Annotations, "rlark.io/robot-restart")
	if !pullManagementAnnotations(management, local) || len(local.Annotations) != 0 {
		t.Fatalf("the restart taken away stays: %v", local.Annotations)
	}
}

func TestTheStationMarkReachesTheRobotAndGoesWithIt(t *testing.T) {
	mark := `{"mark":"repair","reason":"换夹爪","by":"op","at":"2026-11-26T10:00:00Z"}`
	management := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"rlark.io/station-mark-set": mark}}}
	local := &corev1.Node{}
	if !pullManagementAnnotations(management, local) || local.Annotations["rlark.io/station-mark-set"] != mark {
		t.Fatalf("the mark did not go down: %v", local.Annotations)
	}
	if merged := mergeManagementAnnotations(map[string]string{}, local.Annotations); len(merged) != 0 {
		t.Fatalf("the mark went back up: %v", merged)
	}
	delete(management.Annotations, "rlark.io/station-mark-set")
	if !pullManagementAnnotations(management, local) || len(local.Annotations) != 0 {
		t.Fatalf("the cleared mark stays: %v", local.Annotations)
	}
}

func TestDrainDoesNotStopTasksWhosePodsFinished(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = rlarkv1alpha1.AddToScheme(scheme)
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "cluster", UID: "task-uid"}},
	).Build()
	local := fake.NewClientBuilder().WithScheme(scheme).
		WithIndex(&corev1.Pod{}, podNodeNameField, func(object client.Object) []string { return []string{object.(*corev1.Pod).Spec.NodeName} }).
		WithObjects(&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "task-0-abcde", Namespace: "runtime", Annotations: map[string]string{
				"rlark.io/management-task-namespace": "cluster", "rlark.io/management-task-name": "task", "rlark.io/management-task-uid": "task-uid",
			}},
			Spec: corev1.PodSpec{NodeName: "node"}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
		}).Build()
	r := &pullNodeReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local, ManagementClient: management}}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "node-uid"}}
	if err := r.recordDrainRequests(context.Background(), node, &rlarkv1alpha1.NodeOperationRequest{ID: "drain-1"}); err != nil {
		t.Fatal(err)
	}
	var task rlarkv1alpha1.Task
	if err := management.Get(context.Background(), types.NamespacedName{Namespace: "cluster", Name: "task"}, &task); err != nil || len(task.Spec.DrainRequests) != 0 {
		t.Fatalf("drain requests=%#v, %v", task.Spec.DrainRequests, err)
	}
}

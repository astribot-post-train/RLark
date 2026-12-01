package node

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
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

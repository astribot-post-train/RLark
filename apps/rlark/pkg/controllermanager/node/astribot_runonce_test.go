package node

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
)

// A completed Node drain keeps the Tasks it stopped suspended. A run-once Task that had ended keeps its result: suspended,
// its Job would be deleted and the Task run again.
func TestCompletedDrainLeavesAFinishedRunOnceTask(t *testing.T) {
	for phase, stopped := range map[rlarkv1alpha1.TaskPhase]bool{
		rlarkv1alpha1.TaskPhaseSucceeded: false,
		rlarkv1alpha1.TaskPhaseFailed:    false,
		rlarkv1alpha1.TaskPhaseStopped:   true,
	} {
		t.Run(string(phase), func(t *testing.T) {
			node := &rlarkv1alpha1.Node{
				ObjectMeta: metav1.ObjectMeta{Name: "node-a", Namespace: "cluster-a"},
				Spec:       rlarkv1alpha1.NodeSpec{Operations: []rlarkv1alpha1.NodeOperationRequest{{ID: "drain-1", Type: rlarkv1alpha1.NodeOperationDrain}}},
				Status:     rlarkv1alpha1.NodeStatus{KubernetesNodeUID: "node-uid"},
			}
			task := &rlarkv1alpha1.Task{
				ObjectMeta: metav1.ObjectMeta{Name: "task-a", Namespace: "cluster-a", Generation: 3},
				Spec:       rlarkv1alpha1.TaskSpec{DrainRequests: []rlarkv1alpha1.TaskDrainRequest{{OperationID: "drain-1", NodeUID: "node-uid", NodeName: "node-a"}}},
				Status: rlarkv1alpha1.TaskStatus{Phase: phase, DrainRequests: []rlarkv1alpha1.TaskDrainStatus{{
					OperationID: "drain-1", NodeUID: "node-uid", ObservedGeneration: 3, State: rlarkv1alpha1.TaskDrainStateWaitingForReschedule,
				}}},
			}
			task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesJob
			c := fake.NewClientBuilder().WithScheme(newNodeTestScheme(t)).WithStatusSubresource(node).WithObjects(node, task).Build()
			r := &Reconciler{Client: c, Now: time.Now, LeaseTimeout: time.Minute}
			for range 3 {
				if _, err := r.Reconcile(context.Background(), requestFor("cluster-a", "node-a")); err != nil {
					t.Fatal(err)
				}
			}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(node), node); err != nil || len(node.Spec.Operations) != 0 {
				t.Fatalf("operations = %#v, %v; want the drain retired", node.Spec.Operations, err)
			}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(task), task); err != nil || len(task.Spec.DrainRequests) != 0 {
				t.Fatalf("drain requests = %#v, %v; want them released", task.Spec.DrainRequests, err)
			}
			marked := task.Annotations[rlarkv1alpha1.NodeDrainStoppedAnnotation] != "" || task.Annotations[rlarkv1alpha1.NodeDrainSuspendedAnnotation] != ""
			if marked != stopped || task.Spec.Suspended != stopped {
				t.Fatalf("annotations = %v, suspended = %v; want stopped %v", task.Annotations, task.Spec.Suspended, stopped)
			}
		})
	}
}

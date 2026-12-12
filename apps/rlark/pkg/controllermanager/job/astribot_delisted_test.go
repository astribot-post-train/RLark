package job

import (
	"context"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
)

// A Job whose Task sits in a Cluster that was delisted (its Agent gone, the Task never reports Stopped) is not held
// by it: a spec moving the Task elsewhere is applied, and deleting the Job finishes.
func TestDelistedClusterTaskDoesNotHoldJob(t *testing.T) {
	template := placementRayTaskTemplate(t, "proxy", rlarkv1alpha1.TaskPlacementSpec{NodeSelector: map[string]string{"zone": "new"}})
	template.Workload.Template = validJobTaskTemplate("proxy").Workload.Template
	job := &rlarkv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job", UID: types.UID("job-uid"), Finalizers: []string{CleanupFinalizer}, Generation: 2},
		Spec:       rlarkv1alpha1.JobSpec{Tasks: []rlarkv1alpha1.JobTaskTemplate{template}},
		Status: rlarkv1alpha1.JobStatus{
			Phase:              rlarkv1alpha1.JobPhaseRunning,
			ObservedGeneration: 1,
			Tasks:              []rlarkv1alpha1.JobTaskStatus{{Name: "proxy", Phase: rlarkv1alpha1.TaskPhaseRunning}},
		},
	}
	scheme := jobTestScheme(t)
	old := buildTask(job, template, "job-proxy", "gone")
	old.Finalizers = []string{common.TaskAgentCleanupFinalizer}
	old.Spec.Suspended = true
	old.Status.Phase = rlarkv1alpha1.TaskPhaseRunning
	if err := ctrl.SetControllerReference(job, old, scheme); err != nil {
		t.Fatal(err)
	}
	delisted := onlineCluster("gone")
	delisted.Spec.Delisted = true
	c := jobTestClientBuilder(scheme).WithStatusSubresource(job).
		WithObjects(job, old, delisted, onlineCluster("cloud"), schedulableNode("n", "cloud", map[string]string{"zone": "new"})).Build()
	r := &Reconciler{Client: c, Scheme: scheme}
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}
	ctx := context.Background()

	for range 2 {
		if _, err := r.Reconcile(ctx, request); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(old), old); !apierrors.IsNotFound(err) {
		t.Fatalf("Task in the delisted Cluster: %v, want it deleted", err)
	}
	var moved rlarkv1alpha1.Task
	if err := c.Get(ctx, client.ObjectKey{Namespace: "cloud", Name: "job-proxy"}, &moved); err != nil {
		t.Fatalf("Task was not placed in the listed Cluster: %v", err)
	}
	if err := c.Get(ctx, request.NamespacedName, job); err != nil || job.Status.ObservedGeneration != job.Generation {
		t.Fatalf("observedGeneration = %d, generation %d, %v", job.Status.ObservedGeneration, job.Generation, err)
	}

	// The same holds when the Job is deleted with a Task left in the delisted Cluster.
	left := buildTask(job, template, "job-proxy", "gone")
	left.Finalizers = []string{common.TaskAgentCleanupFinalizer}
	left.Status.Phase = rlarkv1alpha1.TaskPhaseRunning
	if err := ctrl.SetControllerReference(job, left, scheme); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, left); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, job); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(left), left); !apierrors.IsNotFound(err) {
		t.Fatalf("Task in the delisted Cluster after the Job was deleted: %v, want it deleted", err)
	}
}

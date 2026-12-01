package task

import (
	"context"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/host"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// runOnceAgent is a cluster Agent with one run-once Task. reconcile is full passes with the given --image; it returns
// the Task and its Job, nil when they are gone.
type runOnceAgent struct {
	t          *testing.T
	management client.Client
	local      client.Client
}

func newRunOnceAgent(t *testing.T) runOnceAgent {
	scheme := executionScheme(t)
	task := claimedExecutionTask(rlarkv1alpha1.TaskPhasePending)
	task.Annotations[host.TaskClaimedCarrierTypeAnnotation] = taskapi.CarrierTypeKubernetesJob
	task.Spec.Workload.Parameters.Raw = []byte(`{"prepare":{"inline":"true"}}`)
	task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesJob
	task.Spec.Workload.Carrier.Parameters.Raw = nil
	task.Spec.Workload.Template.Spec.Containers = []corev1.Container{{Name: "main", Image: "example:v1"}}
	return runOnceAgent{
		t:          t,
		management: fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(task).WithObjects(task).Build(),
		// The API server gives a Job its selector.
		local: executionFakeBuilder(scheme).WithStatusSubresource(&batchv1.Job{}).WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, object client.Object, options ...client.CreateOption) error {
				if job, ok := object.(*batchv1.Job); ok {
					job.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{batchv1.ControllerUidLabel: "job-uid"}}
				}
				return c.Create(ctx, object, options...)
			},
		}).Build(),
	}
}

func (a runOnceAgent) reconcile(image string) (*rlarkv1alpha1.Task, *batchv1.Job) {
	a.t.Helper()
	execution, err := newTestKubernetesExecutionCoordinator(a.local, image)
	if err != nil {
		a.t.Fatal(err)
	}
	controller := newHostedTestController(a.t, base.Controller{AgentType: string(rlarkv1alpha1.AgentTypeKubernetes), ManagementNamespace: "cluster", ManagementClient: a.management, LocalKubeClient: a.local}, execution)
	// A cleanup removes one object of the Task a pass.
	for range 6 {
		if _, err := controller.host.Reconcile(context.Background(), client.ObjectKey{Namespace: "default", Name: "task"}); err != nil {
			a.t.Fatal(err)
		}
	}
	task, job := &rlarkv1alpha1.Task{}, &batchv1.Job{}
	if err := a.management.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "task"}, task); apierrors.IsNotFound(err) {
		task = nil
	} else if err != nil {
		a.t.Fatal(err)
	}
	if err := a.local.Get(context.Background(), client.ObjectKey{Namespace: tenant.DefaultNamespace, Name: "task"}, job); apierrors.IsNotFound(err) {
		job = nil
	} else if err != nil {
		a.t.Fatal(err)
	}
	return task, job
}

// A run-once Task's Pod runs as it was made, and once its Job ended the Task is not run again: not when the Job is
// gone, and not for a Node drain, which is told that the Task holds nothing.
func TestRunOnceTaskRunsOnce(t *testing.T) {
	agent := newRunOnceAgent(t)
	task, job := agent.reconcile("rlark:v1")
	if job == nil || task.Status.Phase != rlarkv1alpha1.TaskPhasePending {
		t.Fatalf("job=%v status=%#v", job, task.Status)
	}
	if _, upgraded := agent.reconcile("rlark:v2"); upgraded.Spec.Template.Spec.InitContainers[0].Image != "rlark:v1" {
		t.Fatalf("Pod template changed: %#v", upgraded.Spec.Template)
	}

	_, job = agent.reconcile("rlark:v2")
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	if err := agent.local.Status().Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if task, _ = agent.reconcile("rlark:v2"); task.Status.Phase != rlarkv1alpha1.TaskPhaseSucceeded {
		t.Fatalf("status=%#v", task.Status)
	}

	if err := agent.local.Delete(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	task.Spec.DrainRequests = []rlarkv1alpha1.TaskDrainRequest{{OperationID: "drain-1", NodeUID: "node-uid", NodeName: "node"}}
	if err := agent.management.Update(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	task, job = agent.reconcile("rlark:v2")
	if job != nil || task.Status.Phase != rlarkv1alpha1.TaskPhaseSucceeded {
		t.Fatalf("job=%v status=%#v", job, task.Status)
	}
	if drains := task.Status.DrainRequests; len(drains) != 1 || drains[0].State != rlarkv1alpha1.TaskDrainStateWaitingForReschedule {
		t.Fatalf("drain status=%#v", drains)
	}
}

func TestNodeDrainRestartsARunningRunOnceTask(t *testing.T) {
	agent := newRunOnceAgent(t)
	task, job := agent.reconcile("rlark:v1")
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: job.Namespace, Name: "task-0", Labels: job.Spec.Selector.MatchLabels,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(job, batchv1.SchemeGroupVersion.WithKind("Job"))},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	if err := agent.local.Create(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	if task, _ = agent.reconcile("rlark:v1"); task.Status.Phase != rlarkv1alpha1.TaskPhaseRunning {
		t.Fatalf("status=%#v", task.Status)
	}

	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: task.Namespace, Name: "node"}, Spec: rlarkv1alpha1.NodeSpec{Operations: []rlarkv1alpha1.NodeOperationRequest{{ID: "drain-1", Type: rlarkv1alpha1.NodeOperationDrain}}}}
	if err := agent.management.Create(context.Background(), node); err != nil {
		t.Fatal(err)
	}
	task.Spec.DrainRequests = []rlarkv1alpha1.TaskDrainRequest{{OperationID: "drain-1", NodeUID: "node-uid", NodeName: "node"}}
	if err := agent.management.Update(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if task, job = agent.reconcile("rlark:v1"); job != nil || task.Status.Phase != rlarkv1alpha1.TaskPhaseStopped {
		t.Fatalf("drained: job=%v status=%#v", job, task.Status)
	}

	// Kubernetes deletes the Pod with its Job.
	if err := agent.local.Delete(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	if err := agent.management.Delete(context.Background(), node); err != nil {
		t.Fatal(err)
	}
	if task, job = agent.reconcile("rlark:v1"); job == nil || task.Status.Phase != rlarkv1alpha1.TaskPhasePending {
		t.Fatalf("undrained: job=%v status=%#v", job, task.Status)
	}
}

func TestSuspendingARunOnceTaskDeletesItsJob(t *testing.T) {
	agent := newRunOnceAgent(t)
	task, _ := agent.reconcile("rlark:v1")
	task.Spec.Suspended = true
	if err := agent.management.Update(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	task, job := agent.reconcile("rlark:v1")
	if job != nil || task.Status.Phase != rlarkv1alpha1.TaskPhaseStopped {
		t.Fatalf("job=%v status=%#v", job, task.Status)
	}
}

func TestDeletingAFinishedRunOnceTaskDeletesItsJob(t *testing.T) {
	agent := newRunOnceAgent(t)
	_, job := agent.reconcile("rlark:v1")
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Message: "exit code 3"}}
	if err := agent.local.Status().Update(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	task, _ := agent.reconcile("rlark:v1")
	if task.Status.Phase != rlarkv1alpha1.TaskPhaseFailed || task.Status.Message != "exit code 3" {
		t.Fatalf("status=%#v", task.Status)
	}
	if err := agent.management.Delete(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if task, job = agent.reconcile("rlark:v1"); task != nil || job != nil {
		t.Fatalf("after deletion: task=%v job=%v", task, job)
	}
}

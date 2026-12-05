package job

import (
	"context"
	"testing"

	"github.com/go-logr/logr"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
)

func runOnceJob(t *testing.T, parameters string) *rlarkv1alpha1.Job {
	t.Helper()
	job := gpuJob(t)
	job.Spec.Tasks[0].Workload.Carrier.Type = taskapi.CarrierTypeKubernetesJob
	job.Spec.Tasks[0].Workload.Carrier.Parameters = apiextensionsv1.JSON{Raw: []byte(parameters)}
	return job
}

func TestValidateRunOnceTaskTemplates(t *testing.T) {
	for _, tt := range []struct {
		name       string
		parameters string
		head       bool
		instances  int32
		wantError  string
	}{
		{name: "one", instances: 1},
		{name: "several", parameters: `{"completions":2}`, instances: 2},
		{name: "none", parameters: `{"completions":0}`, wantError: "spec.tasks[0].workload.carrier.parameters: completions must be a positive integer"},
		{name: "unknown parameter", parameters: `{"replicas":2}`, wantError: `spec.tasks[0].workload.carrier.parameters: decode task extension parameters: json: unknown field "replicas"`},
		{name: "head", head: true, wantError: "spec.tasks[0].workload.carrier rlinf.io/kubernetes-job requires a Job without a head"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			job := runOnceJob(t, tt.parameters)
			job.Spec.Tasks[0].Head = tt.head
			err := validateTaskTemplates(job)
			if tt.wantError != "" {
				if err == nil || err.Error() != tt.wantError {
					t.Fatalf("error=%v, want %q", err, tt.wantError)
				}
				return
			}
			if err != nil || taskReplicas(job.Spec.Tasks[0]) != tt.instances {
				t.Fatalf("error=%v instances=%d, want %d", err, taskReplicas(job.Spec.Tasks[0]), tt.instances)
			}
		})
	}
}

// The Job ends as its run-once Task does. The Task stays, with its result, where it ran: also when its Nodes are gone
// and another cluster has Nodes it selects, where a new Task would run again.
func TestRunOnceTaskEndsItsJobAndStays(t *testing.T) {
	for end, want := range map[rlarkv1alpha1.TaskPhase]rlarkv1alpha1.JobPhase{
		rlarkv1alpha1.TaskPhaseSucceeded: rlarkv1alpha1.JobPhaseSucceeded,
		rlarkv1alpha1.TaskPhaseFailed:    rlarkv1alpha1.JobPhaseFailed,
	} {
		t.Run(string(end), func(t *testing.T) {
			job := runOnceJob(t, "")
			task, err := desiredTask(job, job.Spec.Tasks[0], "job-worker", "cloud", false)
			if err != nil {
				t.Fatal(err)
			}
			scheme := jobTestScheme(t)
			if err := ctrl.SetControllerReference(job, task, scheme); err != nil {
				t.Fatal(err)
			}
			task.Status.Phase = end
			c := jobTestClientBuilder(scheme).WithStatusSubresource(job).
				WithObjects(job, task, gpuNode("other", 8), onlineCluster("other"), onlineCluster("cloud")).Build()
			r := &Reconciler{Client: c, Scheme: scheme}
			for range 2 {
				if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
					t.Fatal(err)
				}
			}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), job); err != nil || job.Status.Phase != want || job.Status.EndTime == nil {
				t.Fatalf("Job status = %+v, %v; want %s", job.Status, err, want)
			}
			var tasks rlarkv1alpha1.TaskList
			if err := c.List(context.Background(), &tasks); err != nil || len(tasks.Items) != 1 || tasks.Items[0].Namespace != "cloud" || tasks.Items[0].Spec.Suspended {
				t.Fatalf("Tasks = %+v, %v", tasks.Items, err)
			}
		})
	}
}

func TestJobRunsWhileSomeOfItsTasksHaveSucceeded(t *testing.T) {
	job := &rlarkv1alpha1.Job{Status: rlarkv1alpha1.JobStatus{Phase: rlarkv1alpha1.JobPhaseRunning, Tasks: []rlarkv1alpha1.JobTaskStatus{
		{Phase: rlarkv1alpha1.TaskPhaseSucceeded}, {Phase: rlarkv1alpha1.TaskPhaseRunning},
	}}}
	if event := (&Reconciler{}).evaluateJobEvent(job); event != EventTasksRunning {
		t.Fatalf("event=%q, want %q", event, EventTasksRunning)
	}
}

// runOnceJobTask is a run-once Task of job in the cluster "cloud".
func runOnceJobTask(t *testing.T, job *rlarkv1alpha1.Job, phase rlarkv1alpha1.TaskPhase, drainMarker string) *rlarkv1alpha1.Task {
	t.Helper()
	task, err := desiredTask(job, job.Spec.Tasks[0], "job-worker", "cloud", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := ctrl.SetControllerReference(job, task, jobTestScheme(t)); err != nil {
		t.Fatal(err)
	}
	task.Annotations[drainMarker] = "true"
	task.Status.Phase = phase
	return task
}

// A drain marks a Task that is still running; the Task may end before anything stops it. It then stays with its result,
// while one that a drain stops goes where its template is placed.
func TestDrainMarkerOnARunOnceTask(t *testing.T) {
	for phase, want := range map[rlarkv1alpha1.TaskPhase]string{
		rlarkv1alpha1.TaskPhaseSucceeded: "cloud",
		rlarkv1alpha1.TaskPhaseFailed:    "cloud",
		rlarkv1alpha1.TaskPhaseRunning:   "other",
	} {
		for _, marker := range []string{rlarkv1alpha1.ClusterStoppedAnnotation, rlarkv1alpha1.NodeDrainStoppedAnnotation} {
			t.Run(string(phase)+" "+marker, func(t *testing.T) {
				job := runOnceJob(t, "")
				task := runOnceJobTask(t, job, phase, marker)
				scheme := jobTestScheme(t)
				c := jobTestClientBuilder(scheme).WithObjects(task, gpuNode("other", 8), onlineCluster("other"), onlineCluster("cloud")).Build()
				r := &Reconciler{Client: c, Scheme: scheme}
				if namespace, err := r.placeTask(context.Background(), job, &job.Spec.Tasks[0]); err != nil || namespace != want {
					t.Fatalf("placed in %q, %v; want %q", namespace, err, want)
				}
			})
		}
	}
}

// The drained cluster is cordoned, so the Job's second Task cannot be placed and the drain's stops are applied at once:
// to the first Task while it runs, not when it has ended.
func TestClusterDrainStopLeavesAFinishedRunOnceTask(t *testing.T) {
	for phase, suspended := range map[rlarkv1alpha1.TaskPhase]bool{
		rlarkv1alpha1.TaskPhaseSucceeded: false,
		rlarkv1alpha1.TaskPhaseFailed:    false,
		rlarkv1alpha1.TaskPhaseRunning:   true,
	} {
		t.Run(string(phase), func(t *testing.T) {
			job := runOnceJob(t, "")
			second := job.Spec.Tasks[0]
			second.Name = "second"
			job.Spec.Tasks = append(job.Spec.Tasks, second)
			task := runOnceJobTask(t, job, phase, rlarkv1alpha1.ClusterStoppedAnnotation)
			cordoned := onlineCluster("cloud")
			cordoned.Status.Phase = rlarkv1alpha1.ClusterCordoned
			scheme := jobTestScheme(t)
			c := jobTestClientBuilder(scheme).WithObjects(task, gpuNode("cloud", 8), cordoned).Build()
			r := &Reconciler{Client: c, Scheme: scheme}
			if _, err := r.dispatchTasks(context.Background(), job, logr.Discard()); (err == nil) != suspended {
				t.Fatalf("dispatch error = %v", err)
			}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(task), task); err != nil || task.Spec.Suspended != suspended {
				t.Fatalf("suspended = %v, %v; want %v", task.Spec.Suspended, err, suspended)
			}
		})
	}
}

package kubernetes_test

import (
	"context"
	"encoding/json"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	compatibility "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes"
	kubernetesworkload "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/coordination"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/execution/workload"
)

func runOnceTask(t *testing.T, carrier string, parameters taskapi.RayExecutionParametersV1) *rlarkv1alpha1.Task {
	t.Helper()
	task := compileTask(kubernetesworkload.CarrierDeployment)
	task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesJob
	task.Spec.Workload.Carrier.Parameters = apiextensionsv1.JSON{Raw: []byte(carrier)}
	raw, err := json.Marshal(parameters)
	if err != nil {
		t.Fatal(err)
	}
	task.Spec.Workload.Parameters.Raw = raw
	return task
}

func TestRayKubernetesAdapterRendersRunOnceTaskAsJob(t *testing.T) {
	prepare, run := &taskapi.InlineScript{Inline: "export A=1"}, &taskapi.InlineScript{Inline: "echo $A"}
	for _, test := range []struct {
		name        string
		carrier     string
		parameters  taskapi.RayExecutionParametersV1
		completions int32
		script      string
	}{
		{name: "prepare only", parameters: taskapi.RayExecutionParametersV1{Prepare: prepare}, completions: 1, script: "export A=1"},
		{name: "run only", carrier: `{}`, parameters: taskapi.RayExecutionParametersV1{Run: run}, completions: 1, script: "echo $A"},
		{name: "both, several instances", carrier: `{"completions":2}`, parameters: taskapi.RayExecutionParametersV1{Prepare: prepare, Run: run}, completions: 2, script: "export A=1\necho $A"},
	} {
		t.Run(test.name, func(t *testing.T) {
			adapter := kubernetesworkload.NewAdapter(workload.TypeID(taskapi.WorkloadTypeRay), namespace)
			plan, err := adapter.Compile(context.Background(), workload.CompileRequest{
				Task:    mustSnapshot(t, runOnceTask(t, test.carrier, test.parameters)),
				Runtime: agentruntime.Info{Kind: compatibility.RuntimeKindKubernetes},
			})
			if err != nil {
				t.Fatal(err)
			}
			primary := findObject(t, plan.Objects, "workload")
			if primary.Kind != (agentruntime.ObjectKind{Group: "batch", Version: "v1", Kind: "Job"}) {
				t.Fatalf("primary kind=%#v", primary.Kind)
			}
			var job batchv1.Job
			if err := json.Unmarshal(primary.Manifest.Object, &job); err != nil {
				t.Fatal(err)
			}
			pod := job.Spec.Template.Spec
			if *job.Spec.BackoffLimit != 0 || pod.RestartPolicy != corev1.RestartPolicyNever || *job.Spec.Completions != test.completions || *job.Spec.Parallelism != test.completions {
				t.Fatalf("job spec=%#v", job.Spec)
			}
			environment := map[string]string{}
			for _, variable := range pod.Containers[0].Env {
				environment[variable.Name] = variable.Value
			}
			if _, found := environment["RLARK_PREPARE_SCRIPT"]; found || environment["RLARK_RUN_SCRIPT"] != test.script {
				t.Fatalf("environment=%#v", environment)
			}
			inventory, err := adapter.Inventory(context.Background(), workload.InventoryRequest{
				Task: agentruntime.TaskIdentity{Logical: agentruntime.LogicalTaskID{Namespace: "management", Name: "task"}, ObjectUID: "task-uid"}, Runtime: agentruntime.Info{Kind: compatibility.RuntimeKindKubernetes},
				Carrier: coordination.CarrierSelector{Type: taskapi.CarrierTypeKubernetesJob, Version: taskapi.CarrierVersionKubernetesV1},
			})
			if err != nil {
				t.Fatal(err)
			}
			if kind := inventory.Candidates[2].Kind; kind != primary.Kind {
				t.Fatalf("cleanup looks for %#v", kind)
			}
		})
	}
}

func TestObserveRunOnceTaskFollowsItsJob(t *testing.T) {
	completions := int32(2)
	instance := func(phase corev1.PodPhase, waiting string) agentruntime.Instance {
		result := agentruntime.Instance{Name: "task-0", Phase: agentruntime.InstancePhase(phase)}
		if waiting != "" {
			result.Conditions = []agentruntime.InstanceCondition{{Scope: "container", Subject: "main", Reason: waiting}}
		}
		return result
	}
	running := instance(corev1.PodRunning, "")
	for _, test := range []struct {
		name       string
		end        batchv1.JobConditionType
		conditions []agentruntime.ObjectCondition
		instances  []agentruntime.Instance
		phase      rlarkv1alpha1.TaskPhase
		message    string
	}{
		{name: "no Pod yet", phase: rlarkv1alpha1.TaskPhasePending},
		{name: "Pods cannot be created", conditions: []agentruntime.ObjectCondition{{Scope: "object", Subject: "task", Reason: "FailedCreate", Message: "quota"}}, phase: rlarkv1alpha1.TaskPhasePending, message: "workload task: quota"},
		{name: "one starting", instances: []agentruntime.Instance{running, instance(corev1.PodPending, "ContainerCreating")}, phase: rlarkv1alpha1.TaskPhasePending},
		{name: "image does not pull", instances: []agentruntime.Instance{running, instance(corev1.PodPending, "ImagePullBackOff")}, phase: rlarkv1alpha1.TaskPhasePending, message: "pod task-0 container main: ImagePullBackOff"},
		{name: "running", instances: []agentruntime.Instance{running, running}, phase: rlarkv1alpha1.TaskPhaseRunning},
		{name: "one done", instances: []agentruntime.Instance{running, instance(corev1.PodSucceeded, "")}, phase: rlarkv1alpha1.TaskPhaseRunning},
		{name: "one failed, the Job not yet", instances: []agentruntime.Instance{running, instance(corev1.PodFailed, "OOMKilled")}, phase: rlarkv1alpha1.TaskPhaseRunning},
		{name: "complete", end: batchv1.JobComplete, phase: rlarkv1alpha1.TaskPhaseSucceeded},
		{name: "failed", end: batchv1.JobFailed, instances: []agentruntime.Instance{instance(corev1.PodFailed, "Error")}, phase: rlarkv1alpha1.TaskPhaseFailed, message: "exit code 3"},
	} {
		t.Run(test.name, func(t *testing.T) {
			job := &batchv1.Job{Spec: batchv1.JobSpec{Completions: &completions}}
			if test.end != "" {
				job.Status.Conditions = []batchv1.JobCondition{{Type: test.end, Status: corev1.ConditionTrue, Message: test.message}}
			}
			manifest, _ := json.Marshal(job)
			phase, message, err := kubernetesworkload.ObserveObject(kubernetesworkload.CarrierJob, agentruntime.Object{Manifest: agentruntime.TypedManifest{Object: manifest}, Conditions: test.conditions}, agentruntime.InstanceSnapshot{Instances: test.instances})
			if err != nil || phase != test.phase || message != test.message {
				t.Fatalf("got (%q,%q,%v), want (%q,%q)", phase, message, err, test.phase, test.message)
			}
		})
	}
}

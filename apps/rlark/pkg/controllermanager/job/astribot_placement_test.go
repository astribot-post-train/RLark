package job

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func gpuNode(namespace string, available int32) *rlarkv1alpha1.Node {
	node := schedulableNode("gpu", namespace, map[string]string{"pool": "train"})
	node.Status.CapabilitySnapshot.Devices = []rlarkv1alpha1.NodeDeviceCapability{{Category: string(gpuResource), Count: 8, Available: available}}
	return node
}

func onlineCluster(name string) *rlarkv1alpha1.Cluster {
	return &rlarkv1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: rlarkv1alpha1.ClusterSpec{AgentNamespace: name}, Status: rlarkv1alpha1.ClusterStatus{Phase: rlarkv1alpha1.ClusterOnline}}
}

func gpuJob(t *testing.T) *rlarkv1alpha1.Job {
	t.Helper()
	template := placementRayTaskTemplate(t, "worker", rlarkv1alpha1.TaskPlacementSpec{NodeSelector: map[string]string{"pool": "train"}})
	template.Workload.Template = validJobTaskTemplate("worker").Workload.Template
	template.Workload.Template.Spec.Containers[0].Resources.Requests = corev1.ResourceList{gpuResource: resource.MustParse("8")}
	return &rlarkv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job", UID: types.UID("job-uid"), Finalizers: []string{CleanupFinalizer}, Generation: 1},
		Spec:       rlarkv1alpha1.JobSpec{Tasks: []rlarkv1alpha1.JobTaskTemplate{template}},
		Status: rlarkv1alpha1.JobStatus{
			Phase: rlarkv1alpha1.JobPhasePending,
			Tasks: []rlarkv1alpha1.JobTaskStatus{{Name: "worker", Phase: rlarkv1alpha1.TaskPhasePending}},
		},
	}
}

// A Task whose own Pods use every GPU of its node stays there, with its status followed, whether or not another
// cluster has GPUs left.
func TestReconcileKeepsTaskOnNodeItFills(t *testing.T) {
	for _, tt := range []struct {
		name  string
		other []client.Object
	}{
		{name: "no other cluster"},
		{name: "another cluster with free GPUs", other: []client.Object{gpuNode("a-idle", 8), onlineCluster("a-idle")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			job := gpuJob(t)
			task, err := desiredTask(job, job.Spec.Tasks[0], "job-worker", "cloud", false)
			if err != nil {
				t.Fatal(err)
			}
			scheme := jobTestScheme(t)
			if err := ctrl.SetControllerReference(job, task, scheme); err != nil {
				t.Fatal(err)
			}
			task.Status.Phase = rlarkv1alpha1.TaskPhaseRunning
			c := jobTestClientBuilder(scheme).WithStatusSubresource(job).
				WithObjects(job, task, gpuNode("cloud", 0), onlineCluster("cloud")).WithObjects(tt.other...).Build()
			r := &Reconciler{Client: c, Scheme: scheme}
			if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), job); err != nil {
				t.Fatal(err)
			}
			if job.Status.Phase != rlarkv1alpha1.JobPhaseRunning || job.Status.Tasks[0].Phase != rlarkv1alpha1.TaskPhaseRunning {
				t.Fatalf("Job status = %+v, want Running", job.Status)
			}
			if err := c.Get(context.Background(), client.ObjectKeyFromObject(task), task); err != nil || task.Spec.Suspended {
				t.Fatalf("Task suspended = %v, %v; want it kept running", task.Spec.Suspended, err)
			}
		})
	}
}

func TestNewTaskNeedsFreeGPUs(t *testing.T) {
	scheme := jobTestScheme(t)
	job := gpuJob(t)
	c := jobTestClientBuilder(scheme).WithObjects(gpuNode("cloud", 0), onlineCluster("cloud")).Build()
	r := &Reconciler{Client: c, Scheme: scheme}
	if _, err := r.placeTask(context.Background(), job, &job.Spec.Tasks[0]); err == nil {
		t.Fatal("a new Task was placed on a node without free GPUs")
	}
}

package job

import (
	"context"
	"slices"
	"testing"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func rdmaJob(t *testing.T, names ...string) *rlarkv1alpha1.Job {
	t.Helper()
	job := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job", UID: types.UID("job-uid")}}
	for i, name := range names {
		template := rayTaskTemplate(t, name, i == 0, nil, "")
		gpus := corev1.ResourceList{gpuResource: resource.MustParse("8")}
		template.Workload.Template = &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "main", Resources: corev1.ResourceRequirements{Requests: gpus, Limits: gpus},
			Env: []corev1.EnvVar{{Name: "NCCL_DEBUG", Value: "INFO"}},
		}}}}
		job.Spec.Tasks = append(job.Spec.Tasks, template)
	}
	return job
}

func TestGPUsInSeveralInstancesGetTheClustersRDMA(t *testing.T) {
	scheme := jobTestScheme(t)
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	addon := &rlarkv1alpha1.Addon{
		ObjectMeta: metav1.ObjectMeta{Name: "rdma-device-plugin", Namespace: storageTestCluster},
		Spec: rlarkv1alpha1.AddonSpec{AddonName: "rdma-device-plugin", Values: map[string]string{
			"environment": "NCCL_NET=IB NCCL_IB_HCA=mlx5_0,mlx5_1 NCCL_DEBUG=WARN"}},
	}
	r := &Reconciler{Client: jobTestClientBuilder(scheme).WithObjects(addon).Build(), Scheme: scheme}
	for _, test := range []struct {
		cluster string
		domain  string
		tasks   []string
		rdma    bool
	}{
		{storageTestCluster, "", []string{"head", "worker"}, true},
		{storageTestCluster, "", []string{"head"}, false},
		{"rlark-local-dev-gpu", "", []string{"head", "worker"}, false},
		// Its Tasks talk through the network sidecar, which no RDMA card reaches.
		{storageTestCluster, "training", []string{"head", "worker"}, false},
	} {
		job := rdmaJob(t, test.tasks...)
		job.Spec.Domain = test.domain
		task, err := r.reconcileTaskInNamespace(context.Background(), job, job.Spec.Tasks[0], test.cluster, logr.Discard())
		if err != nil {
			t.Fatal(err)
		}
		container := task.Spec.Workload.Template.Spec.Containers[0]
		if task.Spec.Workload.Template.Spec.HostNetwork != test.rdma {
			t.Fatalf("%+v: host network %v", test, !test.rdma)
		}
		request, limit := container.Resources.Requests["rdma/hca"], container.Resources.Limits["rdma/hca"]
		if !test.rdma {
			if !request.IsZero() || container.SecurityContext != nil || len(container.Env) != 1 {
				t.Fatalf("%+v: container %+v", test, container)
			}
			continue
		}
		want := []corev1.EnvVar{{Name: "NCCL_DEBUG", Value: "INFO"}, {Name: "NCCL_NET", Value: "IB"}, {Name: "NCCL_IB_HCA", Value: "mlx5_0,mlx5_1"}}
		if request.Value() != 1 || limit.Value() != 1 || container.SecurityContext.Capabilities.Add[0] != "IPC_LOCK" || !slices.Equal(container.Env, want) {
			t.Fatalf("container %+v", container)
		}
		if job.Spec.Tasks[0].Workload.Template.Spec.Containers[0].SecurityContext != nil {
			t.Fatal("the Job's own template was rewritten")
		}
		// A reconcile of the same Job leaves its Task alone.
		resolved, err := r.resolveTemplate(context.Background(), job, job.Spec.Tasks[0], test.cluster)
		if err != nil {
			t.Fatal(err)
		}
		desired, err := desiredTask(job, resolved, task.Name, task.Namespace, false)
		if err != nil {
			t.Fatal(err)
		}
		if !taskUpToDate(task, desired) {
			t.Fatal("the stored Task differs from its resolved template")
		}
	}
}

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// checkJob is the Job that checks a new cluster on its node: it prints the node's GPUs, or its host name on a
// machine without; want is what its output must hold.
func checkJob(name, image string, facts rlarkv1alpha1.ClusterProvisionFacts) (*rlarkv1alpha1.Job, string) {
	// A Pod's hostname is its own name: the node it runs on comes from the downward API.
	run, want := "echo node=$NODE_NAME; sleep infinity", "node="+facts.NodeName
	nodeName := &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"}}
	container := corev1.Container{Name: "main", Image: image, ImagePullPolicy: corev1.PullIfNotPresent,
		Env: []corev1.EnvVar{{Name: "NODE_NAME", ValueFrom: nodeName}}}
	if len(facts.GPUs) > 0 {
		run, want = "nvidia-smi -L; sleep infinity", "GPU 0: "
		container.Resources.Limits = corev1.ResourceList{"nvidia.com/gpu": resource.MustParse("1")}
	}
	parameters, _ := json.Marshal(map[string]any{"run": map[string]string{"inline": run}})
	job := &rlarkv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: rlarkv1alpha1.JobSpec{
			// A tag value is at most 10 characters (the Gateway's Job API).
			Tags: []rlarkv1alpha1.JobTag{{Key: "purpose", Values: []string{"check"}}},
			Tasks: []rlarkv1alpha1.JobTaskTemplate{{Name: "check", TaskSpec: rlarkv1alpha1.TaskSpec{
				Role:      "Worker",
				Placement: rlarkv1alpha1.TaskPlacementSpec{NodeSelector: map[string]string{"kubernetes.io/hostname": facts.NodeName}},
				Runtime:   rlarkv1alpha1.TaskRuntimeSpec{Kind: "Kubernetes"},
				Workload: rlarkv1alpha1.TaskWorkloadSpec{
					Kind: "rlinf.io/ray", Version: "v1", Parameters: apiextensionsv1.JSON{Raw: parameters},
					// A replicated carrier states its parameters; without them the cluster's agent cannot decode the Task.
					Carrier: rlarkv1alpha1.TaskWorkloadCarrier{
						Type: "rlinf.io/kubernetes-deployment", Version: "v1", Parameters: apiextensionsv1.JSON{Raw: []byte(`{"replicas":1}`)},
					},
					Template: &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{container}}},
				},
			}}},
		},
	}
	return job, want
}

// accept runs a small Job on the new cluster's node and reads what it printed: the GPUs it was given, or the
// node it ran on. Its image is the release's cluster-check. The Job is deleted once its output is read.
func (r *provisionRun) accept(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	release, err := r.g.currentRelease(ctx)
	if err != nil {
		return "", err
	}
	image := release.Images["cluster-check"]
	if image == "" {
		return "", fmt.Errorf("the release %s states no image cluster-check (a shell, and the C library NVIDIA's tools need) to check a new cluster with", release.Name)
	}
	facts := p.Status.Facts
	name := checkJobName(p.Name)
	if err := r.g.deleteEarlierCheck(ctx, name); err != nil {
		return "", err
	}
	jobs := r.g.kubeClient.RlinfV1alpha1().Jobs()
	job, want := checkJob(name, image, facts)
	tenant.SetIdentity(job, tenant.DefaultID, p.Spec.RequestedBy)
	if _, err := jobs.Create(ctx, job, metav1.CreateOptions{}); err != nil {
		return "", fmt.Errorf("submit the check Job: %w", err)
	}
	defer func() { _ = jobs.Delete(context.WithoutCancel(ctx), name, metav1.DeleteOptions{}) }()
	output := ""
	err = await(10*time.Minute, func() string { return r.g.unprintedCheck(ctx, name, want, output) }, func() (bool, error) {
		var err error
		if output, err = r.g.jobOutput(ctx, name); strings.Contains(output, want) {
			return true, nil
		}
		return false, err
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Job %s on %s printed %q; deleted", name, facts.NodeName, provisioning.LastLine(output, want)), nil
}

// deleteEarlierCheck deletes the Job of an earlier check and waits until it is gone: its finalizer holds it until its
// Pods are.
func (g *Service) deleteEarlierCheck(ctx context.Context, name string) error {
	jobs := g.kubeClient.RlinfV1alpha1().Jobs()
	if err := jobs.Delete(ctx, name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	late := func() string { return "the earlier check Job " + name + " is still being deleted after 5 min" }
	return await(5*time.Minute, late, func() (bool, error) {
		_, err := jobs.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
}

// unprintedCheck says why the check Job did not print want: what it printed, or where it and its Tasks stand.
func (g *Service) unprintedCheck(ctx context.Context, name, want, output string) string {
	if output == "" {
		job, err := g.kubeClient.RlinfV1alpha1().Jobs().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return fmt.Sprintf("the check Job printed no %q in 10 min, and is not read: %s", want, err)
		}
		output = "the Job is " + string(job.Status.Phase)
		for _, task := range job.Status.Tasks {
			output += "; " + task.Name + " " + string(task.Phase) + " " + task.Message
		}
	}
	return fmt.Sprintf("the check Job printed no %q in 10 min: %s", want, strings.TrimSpace(output))
}

func checkJobName(cluster string) string { return "check-" + provisionAgentID(cluster) }

// jobOutput is what the Pods of a Job have printed so far, and why some of it could not be read.
func (g *Service) jobOutput(ctx context.Context, job string) (string, error) {
	ofJob := metav1.ListOptions{LabelSelector: "rlinf.io/job=" + job}
	tasks, err := g.kubeClient.RlinfV1alpha1().Tasks(metav1.NamespaceAll).List(ctx, ofJob)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	var unread []error
	for _, task := range tasks.Items {
		ofTask := metav1.ListOptions{LabelSelector: rlarkv1alpha1.PodLabelTaskName + "=" + task.Name}
		pods, err := g.kubeClient.RlinfV1alpha1().Pods(task.Namespace).List(ctx, ofTask)
		if err != nil {
			unread = append(unread, err)
			continue
		}
		for _, pod := range pods.Items {
			logs, err := g.hooks.FetchPodLogs(ctx, provisionAgentID(task.Namespace), pod.Spec.PodNamespace, pod.Spec.PodName)
			if err != nil {
				unread = append(unread, fmt.Errorf("read the log of Pod %s: %w", pod.Spec.PodName, err))
			}
			out.WriteString(logs)
		}
	}
	return out.String(), errors.Join(unread...)
}

package clusterupgradejob

import (
	"context"
	"errors"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
)

func (d *K8sDriver) MissingJobResult(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob, state *ClusterState) (JobResult, error) {
	return d.attempt.missingJobResult(ctx, d, job, state)
}

// VerifyMissingJobSuccess checks the checkpoint the Job of an imagesAttempt left against the live objects.
func (d *K8sDriver) VerifyMissingJobSuccess(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob) (bool, error) {
	var object corev1.ConfigMap
	if err := d.client.Get(ctx, client.ObjectKey{Namespace: d.namespace, Name: clusterupgrade.CheckpointConfigMap}, &object); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	checkpoint, found, err := clusterupgrade.ReadCheckpoint(&object, string(job.UID))
	if err != nil {
		return false, fmt.Errorf("read upgrade checkpoint: %w", err)
	}
	if !found || !recordsCompletion(checkpoint, job) {
		return false, nil
	}
	var deployment appsv1.Deployment
	if err := d.client.Get(ctx, client.ObjectKey{Namespace: d.namespace, Name: checkpoint.Deployment.Name}, &deployment); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	ready, err := clusterupgrade.DeploymentAtTarget(&deployment, checkpoint.Deployment, checkpoint.Target)
	if errors.Is(err, clusterupgrade.ErrTargetChanged) {
		return false, nil
	}
	if !ready || err != nil || !changedNodeAgents(checkpoint) {
		return ready, err
	}
	return d.nodeAgentsCompleted(ctx, job, checkpoint)
}

// changedNodeAgents reports whether the attempt also changed the managed node Agents' image.
func changedNodeAgents(checkpoint clusterupgrade.Checkpoint) bool {
	return checkpoint.NodeAgent.ClusterUID != ""
}

// recordsCompletion reports whether the attempt's checkpoint says that it finished without rolling back and, when it
// changed the cluster Agent alone, that it installed the requested images.
func recordsCompletion(checkpoint clusterupgrade.Checkpoint, job *rlarkv1alpha1.ClusterUpgradeJob) bool {
	if !checkpoint.Completed || checkpoint.RollingBack || checkpoint.Deployment.UID == "" {
		return false
	}
	if changedNodeAgents(checkpoint) {
		return true
	}
	images, err := clusterupgrade.ParseImages(job.Spec.ConfigPatch)
	return err == nil && checkpoint.Target == images && checkpoint.NodeImage == ""
}

func (d *K8sDriver) nodeAgentsCompleted(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob, checkpoint clusterupgrade.Checkpoint) (bool, error) {
	var cluster rlarkv1alpha1.Cluster
	if err := d.management.Get(ctx, client.ObjectKey{Name: d.managementCluster}, &cluster); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	var daemonSet appsv1.DaemonSet
	if err := d.client.Get(ctx, client.ObjectKey{Namespace: d.namespace, Name: nodeagent.Name}, &daemonSet); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return clusterupgrade.VerifyManagedNodeCompletion(&cluster, &daemonSet, job, checkpoint), nil
}

// retriedJobResult reads the Job's conditions: with a Pod failure policy a failed Pod is replaced, so the Pod
// counts do not say that the Job is over.
func (d *K8sDriver) retriedJobResult(ctx context.Context, job *batchv1.Job) (*JobResult, error) {
	for _, condition := range job.Status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}
		switch condition.Type {
		case batchv1.JobComplete:
			return &JobResult{Status: JobStatusSucceeded, ExitCode: 0}, nil
		case batchv1.JobFailed:
			return d.failedJobResult(ctx, job)
		}
	}
	return &JobResult{Status: JobStatusRunning}, nil
}

// failedJobResult reads only the upgrade container of a Pod owned by this Job.
func (d *K8sDriver) failedJobResult(ctx context.Context, job *batchv1.Job) (*JobResult, error) {
	selector, err := metav1.LabelSelectorAsSelector(job.Spec.Selector)
	if err != nil {
		return nil, fmt.Errorf("build upgrade job selector: %w", err)
	}
	var pods corev1.PodList
	if err := d.client.List(ctx, &pods, client.InNamespace(job.Namespace), client.MatchingLabelsSelector{Selector: selector}); err != nil {
		return nil, fmt.Errorf("list upgrade job pods: %w", err)
	}
	var last *corev1.ContainerStateTerminated
	for _, pod := range pods.Items {
		if !metav1.IsControlledBy(&pod, job) {
			continue
		}
		for _, status := range pod.Status.ContainerStatuses {
			terminated := status.State.Terminated
			if status.Name == "upgrade" && terminated != nil && (last == nil || terminated.FinishedAt.After(last.FinishedAt.Time)) {
				last = terminated
			}
		}
	}
	if last == nil {
		return &JobResult{Status: JobStatusFailed, ExitCode: -1}, nil
	}
	return &JobResult{Status: JobStatusFailed, ExitCode: last.ExitCode, Message: clusterupgrade.PublicMessage(last.Message)}, nil
}

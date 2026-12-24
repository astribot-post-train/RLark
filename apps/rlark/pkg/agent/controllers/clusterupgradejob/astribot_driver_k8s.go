package clusterupgradejob

import (
	"context"
	"errors"
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
)

func (d *K8sDriver) Mode() UpgradeMode {
	switch {
	case d.policy == nil:
		return UpgradeModeUpstream
	case d.policy.Mode == clusterupgrade.DriverStock:
		return UpgradeModeLockedStock
	default:
		return UpgradeModeImages
	}
}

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

func (d *K8sDriver) ownsAttempt(child *rlarkv1alpha1.ClusterUpgradeJob, job *batchv1.Job) bool {
	serviceAccount := clusterupgrade.JobServiceAccount
	if d.Mode() == UpgradeModeLockedStock {
		serviceAccount = clusterupgrade.StockJobServiceAccount
	}
	return job.Name == d.attemptName(child) &&
		job.Labels[clusterupgrade.ChildUIDLabel] == string(child.UID) &&
		job.Spec.Template.Spec.ServiceAccountName == serviceAccount
}

func (d *K8sDriver) attemptName(job *rlarkv1alpha1.ClusterUpgradeJob) string {
	switch d.Mode() {
	case UpgradeModeLockedStock:
		return clusterupgrade.LockedStockJobName(string(job.UID))
	case UpgradeModeImages:
		return clusterupgrade.JobName(string(job.UID))
	default:
		return "upgrade-" + job.Name
	}
}

// validateAttempt checks an attempt under a member policy before anything of it is written.
func (d *K8sDriver) validateAttempt(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob, config string) error {
	if d.policy == nil {
		return nil
	}
	return d.policy.Validate(ctx, d.client, job.Spec.Image, config)
}

// bindConfig makes the configuration of an attempt under a member policy immutable and that attempt's own.
func (d *K8sDriver) bindConfig(cm *corev1.ConfigMap, job *rlarkv1alpha1.ClusterUpgradeJob) {
	if d.policy == nil {
		return
	}
	cm.Immutable = ptr.To(true)
	cm.Labels = map[string]string{clusterupgrade.ChildUIDLabel: string(job.UID)}
}

func (d *K8sDriver) verifyExistingConfig(ctx context.Context, want *corev1.ConfigMap) error {
	if d.policy == nil {
		return nil
	}
	var existing corev1.ConfigMap
	if err := d.client.Get(ctx, client.ObjectKeyFromObject(want), &existing); err != nil {
		return err
	}
	sameAttempt := existing.Labels[clusterupgrade.ChildUIDLabel] == want.Labels[clusterupgrade.ChildUIDLabel]
	sameConfig := existing.Data["deploy-config.yaml"] == want.Data["deploy-config.yaml"]
	if !sameAttempt || !sameConfig || !ptr.Deref(existing.Immutable, false) {
		return fmt.Errorf("existing upgrade configuration does not belong to this immutable attempt")
	}
	return nil
}

// configureJob turns the upstream upgrade Job into the one of the member's mode.
func (d *K8sDriver) configureJob(k8sJob *batchv1.Job, job *rlarkv1alpha1.ClusterUpgradeJob) {
	pod := &k8sJob.Spec.Template.Spec
	executor := &pod.Containers[0]
	if d.policy == nil {
		// Astribot's native component catalog uses a managed node Agent by
		// default. Explicit stock selection keeps this Job on the upstream
		// installer profile without adding the Astribot Lease or retry policy.
		executor.Env = append(executor.Env, corev1.EnvVar{Name: "RLARK_UPGRADE_MODE", Value: clusterupgrade.DriverStock})
		return
	}
	// These executors read their rollback baseline themselves, under the member Lease.
	pod.Volumes = slices.DeleteFunc(pod.Volumes, func(volume corev1.Volume) bool { return volume.Name == "rollback-config" })
	executor.VolumeMounts = slices.DeleteFunc(executor.VolumeMounts, func(mount corev1.VolumeMount) bool { return mount.Name == "rollback-config" })
	if d.Mode() == UpgradeModeLockedStock {
		clusterupgrade.ConfigureLockedStock(k8sJob, string(job.UID), job.Spec.ConfigPatch == "")
	} else {
		clusterupgrade.ConfigureExecutor(k8sJob, *d.policy, string(job.UID), job.Name, d.managementCluster)
	}
}

func (d *K8sDriver) verifyExistingJob(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob, want *batchv1.Job) error {
	if d.policy == nil {
		return nil
	}
	var existing batchv1.Job
	if err := d.client.Get(ctx, client.ObjectKeyFromObject(want), &existing); err != nil {
		return err
	}
	if !d.ownsAttempt(job, &existing) {
		return fmt.Errorf("existing upgrade job does not belong to this attempt")
	}
	return nil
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

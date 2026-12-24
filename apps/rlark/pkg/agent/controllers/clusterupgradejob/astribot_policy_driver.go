package clusterupgradejob

import (
	"context"
	"fmt"
	"slices"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
)

// policyDriver is what the drivers under a member's policy share. Their objects carry the child's UID, their
// configuration is immutable, and their Job reads its rollback baseline itself, under the member Lease.
type policyDriver struct {
	*K8sDriver
	policy   clusterupgrade.JobPolicy
	child    *rlarkv1alpha1.ClusterUpgradeJob
	executor memberlease.ApprovedExecutor
}

func (*policyDriver) FindsOwnBaseline() bool { return true }

func (d *policyDriver) OwnsState(state *ClusterState) bool {
	return state.AttemptUID == string(d.child.UID)
}

func (d *policyDriver) configObject() *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: d.executor.JobName + "-config", Namespace: d.namespace}}
}

// PrepareConfig accepts a configuration that exists already only when an earlier pass of this attempt wrote it.
func (d *policyDriver) PrepareConfig(ctx context.Context, child *rlarkv1alpha1.ClusterUpgradeJob, config string) (string, error) {
	if err := d.policy.Validate(ctx, d.client, child.Spec.Image, config); err != nil {
		return "", err
	}
	const key = "deploy-config.yaml"
	want := d.configObject()
	want.Labels = map[string]string{memberlease.ChildUIDLabel: string(child.UID)}
	want.Immutable = ptr.To(true)
	want.Data = map[string]string{key: config}

	var existing corev1.ConfigMap
	created, err := d.createOrRead(ctx, "configmap", want, &existing)
	if err != nil || created {
		return want.Name, err
	}
	sameAttempt := existing.Labels[memberlease.ChildUIDLabel] == string(child.UID)
	if !sameAttempt || existing.Data[key] != config || !ptr.Deref(existing.Immutable, false) {
		return "", fmt.Errorf("existing upgrade configuration does not belong to this immutable attempt")
	}
	return want.Name, nil
}

// createOrRead creates object, or reads the one that has its name already into existing.
func (d *policyDriver) createOrRead(ctx context.Context, what string, object, existing client.Object) (created bool, err error) {
	err = d.client.Create(ctx, object)
	if apierrors.IsAlreadyExists(err) {
		return false, d.client.Get(ctx, client.ObjectKeyFromObject(object), existing)
	}
	if err != nil {
		return false, fmt.Errorf("create upgrade %s: %w", what, err)
	}
	return true, nil
}

func (d *policyDriver) CleanupConfig(ctx context.Context, _ *rlarkv1alpha1.ClusterUpgradeJob) error {
	return client.IgnoreNotFound(d.client.Delete(ctx, d.configObject()))
}

// policyJob is the upstream upgrade Job under this attempt's name and without the recorded rollback configuration.
func (d *policyDriver) policyJob(child *rlarkv1alpha1.ClusterUpgradeJob, rollbackImage, configRef string) *batchv1.Job {
	const volumeName = "rollback-config"
	job := d.upgradeJob(child, rollbackImage, configRef)
	job.Name = d.executor.JobName
	pod := &job.Spec.Template.Spec
	executor := &pod.Containers[0]
	pod.Volumes = slices.DeleteFunc(pod.Volumes, func(volume corev1.Volume) bool { return volume.Name == volumeName })
	executor.VolumeMounts = slices.DeleteFunc(executor.VolumeMounts, func(mount corev1.VolumeMount) bool { return mount.Name == volumeName })
	return job
}

// startJob accepts a Job that exists already only when an earlier pass of this attempt made it.
func (d *policyDriver) startJob(ctx context.Context, job *batchv1.Job) (string, error) {
	var existing batchv1.Job
	created, err := d.createOrRead(ctx, "job", job, &existing)
	if err != nil || created {
		return job.Name, err
	}
	if !d.owns(&existing) {
		return "", fmt.Errorf("existing upgrade job does not belong to this attempt")
	}
	return job.Name, nil
}

func (d *policyDriver) owns(job *batchv1.Job) bool {
	return job.Name == d.executor.JobName &&
		job.Labels[memberlease.ChildUIDLabel] == string(d.child.UID) &&
		job.Spec.Template.Spec.ServiceAccountName == d.executor.ServiceAccount
}

// CheckJobResult reads the Job's conditions: these Jobs replace a failed Pod, so the Pod counts do not say that the
// Job is over.
func (d *policyDriver) CheckJobResult(ctx context.Context, jobName string) (*JobResult, error) {
	var job batchv1.Job
	err := d.client.Get(ctx, client.ObjectKey{Namespace: d.namespace, Name: jobName}, &job)
	if apierrors.IsNotFound(err) {
		return &JobResult{Status: JobStatusNotFound}, nil
	}
	if err != nil {
		return nil, err
	}
	if !d.owns(&job) {
		return &JobResult{Status: JobStatusFailed, ExitCode: -1, Message: "the local upgrade Job does not belong to this attempt"}, nil
	}
	for _, condition := range job.Status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}
		switch condition.Type {
		case batchv1.JobComplete:
			return &JobResult{Status: JobStatusSucceeded}, nil
		case batchv1.JobFailed:
			return d.failedJobResult(ctx, &job)
		}
	}
	return &JobResult{Status: JobStatusRunning}, nil
}

// lockedStockDriver runs the upstream installer under the member's Lease; the Job itself writes rlark-state.
type lockedStockDriver struct{ *policyDriver }

func (d lockedStockDriver) StateStore() StateStore { return readOnlyState{d.stateStore} }

func (d lockedStockDriver) StartUpgrade(ctx context.Context, child *rlarkv1alpha1.ClusterUpgradeJob, rollbackImage, configRef string) (string, error) {
	job := d.policyJob(child, rollbackImage, configRef)
	clusterupgrade.ConfigureLockedStock(job, string(child.UID), child.Spec.ConfigPatch == "")
	return d.startJob(ctx, job)
}

// readOnlyState leaves the writing of rlark-state to the Job.
type readOnlyState struct{ StateStore }

func (readOnlyState) Save(context.Context, *ClusterState) error { return nil }

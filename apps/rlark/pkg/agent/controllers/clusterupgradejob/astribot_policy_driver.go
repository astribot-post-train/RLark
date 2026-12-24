package clusterupgradejob

import (
	"context"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// policyDriver is what the drivers under a member's policy share. Their objects carry the child's UID, their
// configuration is immutable, and their Job reads its rollback baseline itself, under the member Lease.
type policyDriver struct {
	client            client.Client
	managementCluster string
	policy            clusterupgrade.JobPolicy
	child             *rlarkv1alpha1.ClusterUpgradeJob
	executor          memberlease.ApprovedExecutor
}

const deployConfigKey = "deploy-config.yaml"

func (d *policyDriver) configObject() *corev1.ConfigMap {
	return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: d.executor.JobName + "-config", Namespace: StateStoreNamespace}}
}

func (d *policyDriver) PrepareConfig(ctx context.Context, child *rlarkv1alpha1.ClusterUpgradeJob, config string) (string, error) {
	if err := d.policy.Validate(ctx, d.client, child.Spec.Image, config); err != nil {
		return "", err
	}
	want := d.configObject()
	want.Labels = map[string]string{memberlease.ChildUIDLabel: string(child.UID)}
	want.Immutable = ptr.To(true)
	want.Data = map[string]string{deployConfigKey: config}

	var existing corev1.ConfigMap
	created, err := d.createOrRead(ctx, "configmap", want, &existing)
	if err != nil || created {
		return want.Name, err
	}
	sameAttempt := existing.Labels[memberlease.ChildUIDLabel] == string(child.UID)
	if !sameAttempt || existing.Data[deployConfigKey] != config || !ptr.Deref(existing.Immutable, false) {
		return "", fmt.Errorf("existing upgrade configuration does not belong to this immutable attempt")
	}
	return want.Name, nil
}

// createOrRead creates object, or reads the one that has its name already into existing: the caller accepts that one
// only when an earlier pass of this attempt made it.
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
	return job.Labels[memberlease.ChildUIDLabel] == string(d.child.UID) &&
		job.Spec.Template.Spec.ServiceAccountName == d.executor.ServiceAccount
}

// CheckJobResult reads the Job's conditions: these Jobs replace a failed Pod, so the Pod counts do not say that the
// Job is over.
func (d *policyDriver) CheckJobResult(ctx context.Context, jobName string) (*JobResult, error) {
	var job batchv1.Job
	err := d.client.Get(ctx, client.ObjectKey{Namespace: StateStoreNamespace, Name: jobName}, &job)
	if apierrors.IsNotFound(err) {
		log.FromContext(ctx).Info("upgrade job not found, determining result from spec image", "name", d.child.Name)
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

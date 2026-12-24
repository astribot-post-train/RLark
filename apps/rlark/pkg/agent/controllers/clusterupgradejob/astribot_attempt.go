package clusterupgradejob

import (
	"context"
	"fmt"
	"slices"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// deployConfigKey is where an attempt's ConfigMap holds the configuration its Job mounts.
const deployConfigKey = "deploy-config.yaml"

// attemptKind is everything in which the ways to run an upgrade differ. It is chosen once, when the attempt's driver is
// made.
type attemptKind interface {
	jobName(child *rlarkv1alpha1.ClusterUpgradeJob) string
	// bindConfig checks an attempt's configuration before anything of it is written.
	bindConfig(ctx context.Context, kube client.Client, child *rlarkv1alpha1.ClusterUpgradeJob, cm *corev1.ConfigMap) error
	// adoptConfig and adoptJob decide on an object that exists already: an earlier pass of this attempt made it, or
	// it is not this attempt's.
	adoptConfig(ctx context.Context, kube client.Client, want *corev1.ConfigMap) error
	adoptJob(ctx context.Context, kube client.Client, child *rlarkv1alpha1.ClusterUpgradeJob, want *batchv1.Job) error
	owns(child *rlarkv1alpha1.ClusterUpgradeJob, job *batchv1.Job) bool
	// autoRollback says whether the Job may go back by itself; recordedImage is the image rlark-state holds.
	autoRollback(ctx context.Context, child *rlarkv1alpha1.ClusterUpgradeJob, recordedImage string) bool
	// configureJob turns the upstream upgrade Job into the one of this kind.
	configureJob(job *batchv1.Job, child *rlarkv1alpha1.ClusterUpgradeJob, cluster string)
	// stateStore is what this agent may do with rlark-state.
	stateStore(state StateStore) StateStore
	// missingJobResult is the outcome of an attempt whose Job is gone; state is nil when there is no rlark-state.
	missingJobResult(ctx context.Context, d *K8sDriver, child *rlarkv1alpha1.ClusterUpgradeJob, state *ClusterState) (JobResult, error)
}

// attemptUnder is the attempt a member's policy selects; without a policy the upstream installer runs.
func attemptUnder(policy *clusterupgrade.JobPolicy) attemptKind {
	switch {
	case policy == nil:
		return upstreamAttempt{}
	case policy.Mode == clusterupgrade.DriverStock:
		return lockedStockAttempt{policyAttempt{
			policy: *policy, nameOf: clusterupgrade.LockedStockJobName, serviceAccount: clusterupgrade.StockJobServiceAccount,
		}}
	default:
		return imagesAttempt{policyAttempt{
			policy: *policy, nameOf: clusterupgrade.JobName, serviceAccount: clusterupgrade.JobServiceAccount,
		}}
	}
}

// upstreamAttempt runs the upstream installer, and this agent keeps rlark-state, the image and configuration the
// installer goes back to, around it. Its objects are known by the child's name alone.
type upstreamAttempt struct{}

func (upstreamAttempt) jobName(child *rlarkv1alpha1.ClusterUpgradeJob) string {
	return "upgrade-" + child.Name
}

func (upstreamAttempt) bindConfig(context.Context, client.Client, *rlarkv1alpha1.ClusterUpgradeJob, *corev1.ConfigMap) error {
	return nil
}

func (upstreamAttempt) adoptConfig(context.Context, client.Client, *corev1.ConfigMap) error {
	return nil
}

func (upstreamAttempt) adoptJob(context.Context, client.Client, *rlarkv1alpha1.ClusterUpgradeJob, *batchv1.Job) error {
	return nil
}

func (upstreamAttempt) owns(*rlarkv1alpha1.ClusterUpgradeJob, *batchv1.Job) bool { return true }

// The first upgrade has no recorded image to go back to.
func (upstreamAttempt) autoRollback(ctx context.Context, child *rlarkv1alpha1.ClusterUpgradeJob, recordedImage string) bool {
	if recordedImage == "" && child.Spec.AutoRollback {
		log.FromContext(ctx).Info("first upgrade, disabling auto rollback")
		return false
	}
	return child.Spec.AutoRollback
}

// Astribot's native component catalog uses a managed node Agent by default. Explicit stock selection keeps this Job on
// the upstream installer profile without adding the Astribot Lease or retry policy.
func (upstreamAttempt) configureJob(job *batchv1.Job, _ *rlarkv1alpha1.ClusterUpgradeJob, _ string) {
	executor := &job.Spec.Template.Spec.Containers[0]
	executor.Env = append(executor.Env, corev1.EnvVar{Name: "RLARK_UPGRADE_MODE", Value: clusterupgrade.DriverStock})
}

func (upstreamAttempt) stateStore(state StateStore) StateStore { return state }

func (upstreamAttempt) missingJobResult(ctx context.Context, _ *K8sDriver, child *rlarkv1alpha1.ClusterUpgradeJob, state *ClusterState) (JobResult, error) {
	return recordedResult(ctx, child, state, true), nil
}

// recordedResult takes an upgrade for done when rlark-state holds the requested image; ownRecord says whether the state
// counts for this attempt.
func recordedResult(ctx context.Context, child *rlarkv1alpha1.ClusterUpgradeJob, state *ClusterState, ownRecord bool) JobResult {
	logger, requested, recorded := log.FromContext(ctx), child.Spec.Image, ""
	if state != nil {
		recorded = state.Image
	}
	if ownRecord && requested != "" && recorded == requested {
		logger.Info("state image matches spec target, upgrade succeeded", "image", recorded)
		return JobResult{Status: JobStatusSucceeded}
	}
	logger.Info("state image does not match observed target, upgrade failed", "state", recorded, "observed", requested)
	return JobResult{Status: JobStatusFailed, ExitCode: -1}
}

// policyAttempt is what both kinds under a member's policy share: their objects carry the child's UID, and their
// configuration is immutable.
type policyAttempt struct {
	policy         clusterupgrade.JobPolicy
	nameOf         func(childUID string) string
	serviceAccount string
}

func (a policyAttempt) jobName(child *rlarkv1alpha1.ClusterUpgradeJob) string {
	return a.nameOf(string(child.UID))
}

func (a policyAttempt) bindConfig(ctx context.Context, kube client.Client, child *rlarkv1alpha1.ClusterUpgradeJob, cm *corev1.ConfigMap) error {
	if err := a.policy.Validate(ctx, kube, child.Spec.Image, cm.Data[deployConfigKey]); err != nil {
		return err
	}
	cm.Immutable = ptr.To(true)
	cm.Labels = map[string]string{clusterupgrade.ChildUIDLabel: string(child.UID)}
	return nil
}

func (a policyAttempt) adoptConfig(ctx context.Context, kube client.Client, want *corev1.ConfigMap) error {
	var existing corev1.ConfigMap
	if err := kube.Get(ctx, client.ObjectKeyFromObject(want), &existing); err != nil {
		return err
	}
	sameAttempt := existing.Labels[clusterupgrade.ChildUIDLabel] == want.Labels[clusterupgrade.ChildUIDLabel]
	sameConfig := existing.Data[deployConfigKey] == want.Data[deployConfigKey]
	if !sameAttempt || !sameConfig || !ptr.Deref(existing.Immutable, false) {
		return fmt.Errorf("existing upgrade configuration does not belong to this immutable attempt")
	}
	return nil
}

func (a policyAttempt) adoptJob(ctx context.Context, kube client.Client, child *rlarkv1alpha1.ClusterUpgradeJob, want *batchv1.Job) error {
	var existing batchv1.Job
	if err := kube.Get(ctx, client.ObjectKeyFromObject(want), &existing); err != nil {
		return err
	}
	if !a.owns(child, &existing) {
		return fmt.Errorf("existing upgrade job does not belong to this attempt")
	}
	return nil
}

func (a policyAttempt) owns(child *rlarkv1alpha1.ClusterUpgradeJob, job *batchv1.Job) bool {
	return job.Name == a.jobName(child) &&
		job.Labels[clusterupgrade.ChildUIDLabel] == string(child.UID) &&
		job.Spec.Template.Spec.ServiceAccountName == a.serviceAccount
}

// The executor of either kind finds its own rollback baseline, so the first upgrade may roll back too.
func (a policyAttempt) autoRollback(_ context.Context, child *rlarkv1alpha1.ClusterUpgradeJob, _ string) bool {
	return child.Spec.AutoRollback
}

// dropRollbackConfig takes the rollback configuration out of the Job: these executors read their baseline themselves,
// under the member Lease.
func dropRollbackConfig(pod *corev1.PodSpec) {
	executor := &pod.Containers[0]
	pod.Volumes = slices.DeleteFunc(pod.Volumes, func(volume corev1.Volume) bool { return volume.Name == "rollback-config" })
	executor.VolumeMounts = slices.DeleteFunc(executor.VolumeMounts, func(mount corev1.VolumeMount) bool { return mount.Name == "rollback-config" })
}

// lockedStockAttempt runs the upstream installer under the member's Lease; the Job itself writes rlark-state.
type lockedStockAttempt struct{ policyAttempt }

func (lockedStockAttempt) configureJob(job *batchv1.Job, child *rlarkv1alpha1.ClusterUpgradeJob, _ string) {
	dropRollbackConfig(&job.Spec.Template.Spec)
	clusterupgrade.ConfigureLockedStock(job, string(child.UID), child.Spec.ConfigPatch == "")
}

func (lockedStockAttempt) stateStore(state StateStore) StateStore { return readOnlyState{state} }

func (lockedStockAttempt) missingJobResult(ctx context.Context, _ *K8sDriver, child *rlarkv1alpha1.ClusterUpgradeJob, state *ClusterState) (JobResult, error) {
	return recordedResult(ctx, child, state, state != nil && state.AttemptUID == string(child.UID)), nil
}

// imagesAttempt only changes the Agents' images. The Job reads its rollback baseline from the live objects and leaves a
// checkpoint of its own; rlark-state is neither read nor written.
type imagesAttempt struct{ policyAttempt }

func (a imagesAttempt) configureJob(job *batchv1.Job, child *rlarkv1alpha1.ClusterUpgradeJob, cluster string) {
	dropRollbackConfig(&job.Spec.Template.Spec)
	clusterupgrade.ConfigureExecutor(job, a.policy, string(child.UID), child.Name, cluster)
}

func (imagesAttempt) stateStore(StateStore) StateStore { return noState{} }

func (imagesAttempt) missingJobResult(ctx context.Context, d *K8sDriver, child *rlarkv1alpha1.ClusterUpgradeJob, _ *ClusterState) (JobResult, error) {
	verified, err := d.VerifyMissingJobSuccess(ctx, child)
	if verified {
		return JobResult{Status: JobStatusSucceeded}, err
	}
	return JobResult{
		Status: JobStatusFailed, ExitCode: -1,
		Message: "the upgrade Job disappeared and its outcome could not be verified for this attempt",
	}, err
}

// readOnlyState leaves the writing of rlark-state to the Job.
type readOnlyState struct{ StateStore }

func (readOnlyState) Save(context.Context, *ClusterState) error { return nil }

// noState stands for an rlark-state that an attempt has no part in.
type noState struct{}

func (noState) Get(context.Context) (*ClusterState, error) { return &ClusterState{}, nil }

func (noState) Save(context.Context, *ClusterState) error { return nil }

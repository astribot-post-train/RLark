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
)

// UpgradeMode is what the Job of an attempt runs. It decides who reads and writes rlark-state, the image and
// configuration the upstream installer goes back to.
type UpgradeMode string

const (
	// UpgradeModeUpstream runs the upstream installer; this agent keeps rlark-state around it.
	UpgradeModeUpstream UpgradeMode = "upstream"
	// UpgradeModeLockedStock runs the upstream installer under the member's Lease; the Job itself writes rlark-state.
	UpgradeModeLockedStock UpgradeMode = "locked-stock"
	// UpgradeModeImages only changes the Agents' images. The Job reads its rollback baseline from the live objects and
	// leaves a checkpoint of its own; rlark-state is neither read nor written.
	UpgradeModeImages UpgradeMode = "images"
)

// deployConfigKey is where an attempt's ConfigMap holds the configuration its Job mounts.
const deployConfigKey = "deploy-config.yaml"

// attemptKind is everything the modes differ in. It is chosen once, when the attempt's driver is made.
type attemptKind interface {
	mode() UpgradeMode
	jobName(child *rlarkv1alpha1.ClusterUpgradeJob) string
	// bindConfig checks an attempt's configuration before anything of it is written.
	bindConfig(ctx context.Context, kube client.Client, child *rlarkv1alpha1.ClusterUpgradeJob, cm *corev1.ConfigMap) error
	// adoptConfig and adoptJob decide on an object that exists already: an earlier pass of this attempt made it, or
	// it is not this attempt's.
	adoptConfig(ctx context.Context, kube client.Client, want *corev1.ConfigMap) error
	adoptJob(ctx context.Context, kube client.Client, child *rlarkv1alpha1.ClusterUpgradeJob, want *batchv1.Job) error
	owns(child *rlarkv1alpha1.ClusterUpgradeJob, job *batchv1.Job) bool
	// configureJob turns the upstream upgrade Job into the one of this mode.
	configureJob(job *batchv1.Job, child *rlarkv1alpha1.ClusterUpgradeJob, cluster string)
	// stateStore is what this agent may do with rlark-state.
	stateStore(state StateStore) StateStore
}

// attemptUnder is the attempt a member's policy selects; without a policy the upstream installer runs.
func attemptUnder(policy *clusterupgrade.JobPolicy) attemptKind {
	switch {
	case policy == nil:
		return upstreamAttempt{}
	case policy.Mode == clusterupgrade.DriverStock:
		return policyAttempt{
			policy: *policy, upgradeMode: UpgradeModeLockedStock,
			nameOf: clusterupgrade.LockedStockJobName, serviceAccount: clusterupgrade.StockJobServiceAccount,
		}
	default:
		return policyAttempt{
			policy: *policy, upgradeMode: UpgradeModeImages,
			nameOf: clusterupgrade.JobName, serviceAccount: clusterupgrade.JobServiceAccount,
		}
	}
}

// upstreamAttempt keeps to upstream: its objects are known by the child's name alone.
type upstreamAttempt struct{}

func (upstreamAttempt) mode() UpgradeMode { return UpgradeModeUpstream }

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

// Astribot's native component catalog uses a managed node Agent by default. Explicit stock selection keeps this Job on
// the upstream installer profile without adding the Astribot Lease or retry policy.
func (upstreamAttempt) configureJob(job *batchv1.Job, _ *rlarkv1alpha1.ClusterUpgradeJob, _ string) {
	executor := &job.Spec.Template.Spec.Containers[0]
	executor.Env = append(executor.Env, corev1.EnvVar{Name: "RLARK_UPGRADE_MODE", Value: clusterupgrade.DriverStock})
}

func (upstreamAttempt) stateStore(state StateStore) StateStore { return state }

// policyAttempt runs under a member's policy: its objects carry the child's UID and its configuration is immutable.
type policyAttempt struct {
	policy         clusterupgrade.JobPolicy
	upgradeMode    UpgradeMode
	nameOf         func(childUID string) string
	serviceAccount string
}

func (a policyAttempt) mode() UpgradeMode { return a.upgradeMode }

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

func (a policyAttempt) configureJob(job *batchv1.Job, child *rlarkv1alpha1.ClusterUpgradeJob, cluster string) {
	// These executors read their rollback baseline themselves, under the member Lease.
	pod := &job.Spec.Template.Spec
	executor := &pod.Containers[0]
	pod.Volumes = slices.DeleteFunc(pod.Volumes, func(volume corev1.Volume) bool { return volume.Name == "rollback-config" })
	executor.VolumeMounts = slices.DeleteFunc(executor.VolumeMounts, func(mount corev1.VolumeMount) bool { return mount.Name == "rollback-config" })
	if a.upgradeMode == UpgradeModeLockedStock {
		clusterupgrade.ConfigureLockedStock(job, string(child.UID), child.Spec.ConfigPatch == "")
	} else {
		clusterupgrade.ConfigureExecutor(job, a.policy, string(child.UID), child.Name, cluster)
	}
}

func (a policyAttempt) stateStore(state StateStore) StateStore {
	if a.upgradeMode == UpgradeModeImages {
		return noState{}
	}
	return readOnlyState{state}
}

// readOnlyState leaves the writing of rlark-state to the Job.
type readOnlyState struct{ StateStore }

func (readOnlyState) Save(context.Context, *ClusterState) error { return nil }

// noState stands for an rlark-state that an attempt has no part in.
type noState struct{}

func (noState) Get(context.Context) (*ClusterState, error) { return &ClusterState{}, nil }

func (noState) Save(context.Context, *ClusterState) error { return nil }

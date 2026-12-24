package clusterupgrade

import (
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
)

// The environment through which the Agent hands an attempt to its executor.
const (
	ModeEnv            = "RLARK_UPGRADE_MODE"
	ChildUIDEnv        = "RLARK_UPGRADE_JOB_UID"
	ChildNameEnv       = "RLARK_UPGRADE_CHILD_NAME"
	ClusterEnv         = "RLARK_UPGRADE_CLUSTER"
	DeploymentEnv      = "RLARK_UPGRADE_DEPLOYMENT"
	StockLockEnv       = "RLARK_UPGRADE_STOCK_LOCK"
	ConfigFromStateEnv = "RLARK_UPGRADE_STOCK_CONFIG_FROM_STATE"
	PodNameEnv         = "POD_NAME"
	PodUIDEnv          = "POD_UID"
)

// BrokerTokenMount holds the token with which a managed attempt calls the node image broker.
const BrokerTokenMount = "/var/run/rlark-upgrade/broker"

// ConfigureExecutor applies the member policy to the launcher's single-container
// image-only Job. The launcher sets a deadline and attaches only the immutable
// DeployConfig volume.
func ConfigureExecutor(job *batchv1.Job, policy JobPolicy, childUID, childName, cluster string) {
	bindExecutor(job, policy.Mode, childUID)
	*job.Spec.ActiveDeadlineSeconds += int64(memberlease.ExecutorHandoff.Seconds())
	pod := &job.Spec.Template.Spec
	executor := &pod.Containers[0]
	pod.ServiceAccountName = memberlease.JobServiceAccount
	executor.VolumeMounts[0].ReadOnly = true
	executor.Env = append(executor.Env, corev1.EnvVar{Name: DeploymentEnv, Value: policy.Deployment})
	if policy.Mode != ManagedNodeMode {
		return
	}
	const volume = "node-image-broker-token"
	pod.Volumes = append(pod.Volumes, corev1.Volume{
		Name: volume, VolumeSource: corev1.VolumeSource{
			Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{
				ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
					Audience: memberlease.BrokerAudience, ExpirationSeconds: ptr.To(int64(600)), Path: "token",
				},
			}}},
		},
	})
	executor.VolumeMounts = append(executor.VolumeMounts,
		corev1.VolumeMount{Name: volume, MountPath: BrokerTokenMount, ReadOnly: true})
	executor.Env = append(executor.Env,
		corev1.EnvVar{Name: ClusterEnv, Value: cluster},
		corev1.EnvVar{Name: ChildNameEnv, Value: childName},
	)
}

// ConfigureLockedStock keeps the stock ServiceAccount and enables checkpoint recovery.
// Only the locally pinned executor can be trusted to honor the lock.
func ConfigureLockedStock(job *batchv1.Job, childUID string, useStateConfig bool) {
	bindExecutor(job, DriverStock, childUID)
	// Reserve a rollout timeout for rollback after the forward attempt, and
	// time for two replacement Pods to wait out the previous Lease.
	*job.Spec.ActiveDeadlineSeconds += *job.Spec.ActiveDeadlineSeconds/2 + 2*int64(memberlease.ExecutorHandoff.Seconds())
	container := &job.Spec.Template.Spec.Containers[0]
	container.Env = append(container.Env, corev1.EnvVar{Name: StockLockEnv, Value: "1"})
	if useStateConfig {
		container.Env = append(container.Env, corev1.EnvVar{Name: ConfigFromStateEnv, Value: "1"})
	}
}

// bindExecutor gives the Job what its executor needs to verify its own Pod and Job, and lets another Pod resume it.
func bindExecutor(job *batchv1.Job, mode, childUID string) {
	podField := func(name, path string) corev1.EnvVar {
		field := &corev1.ObjectFieldSelector{FieldPath: path}
		return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{FieldRef: field}}
	}
	metav1.SetMetaDataLabel(&job.ObjectMeta, memberlease.ChildUIDLabel, childUID)
	executor := &job.Spec.Template.Spec.Containers[0]
	executor.Env = append(executor.Env,
		corev1.EnvVar{Name: ModeEnv, Value: mode},
		corev1.EnvVar{Name: ChildUIDEnv, Value: childUID},
		podField(PodNameEnv, "metadata.name"), podField(PodUIDEnv, "metadata.uid"),
	)
	// Retry a lost/disrupted executor, but preserve structured terminal
	// results (including completed rollback) without replaying the work.
	job.Spec.BackoffLimit = ptr.To(int32(2))
	job.Spec.PodReplacementPolicy = ptr.To(batchv1.Failed)
	job.Spec.PodFailurePolicy = &batchv1.PodFailurePolicy{Rules: []batchv1.PodFailurePolicyRule{{
		Action: batchv1.PodFailurePolicyActionFailJob,
		OnExitCodes: &batchv1.PodFailurePolicyOnExitCodesRequirement{
			ContainerName: ptr.To(memberlease.ExecutorContainer),
			Operator:      batchv1.PodFailurePolicyOnExitCodesOpNotIn, Values: []int32{137, 143},
		},
	}}}
}

package clusterupgradejob

import (
	"context"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
)

// K8sDriver is what the drivers of a Kubernetes data plane share (policyDriver).
type K8sDriver struct {
	client            client.Client
	namespace         string
	managementCluster string
	stateStore        StateStore
}

// NewK8sDriver creates a K8sDriver.
func NewK8sDriver(c client.Client, managementCluster string) *K8sDriver {
	return &K8sDriver{
		client:            c,
		namespace:         StateStoreNamespace,
		managementCluster: managementCluster,
		stateStore:        NewConfigMapStateStore(c),
	}
}

// StateStore returns the ConfigMap-backed StateStore.
func (d *K8sDriver) StateStore() StateStore {
	return d.stateStore
}

// upgradeJob is the batchv1.Job that runs the rlark-upgrade image.
func (d *K8sDriver) upgradeJob(job *rlarkv1alpha1.ClusterUpgradeJob, rollbackImage, configRef string) *batchv1.Job {
	timeout := job.Spec.TimeoutSeconds
	if timeout == 0 {
		timeout = 600
	}

	autoRollback := job.Spec.AutoRollback
	volumeMounts := []corev1.VolumeMount{{
		Name:      "deploy-config",
		MountPath: "/etc/rlark/deploy-config.yaml",
		SubPath:   "deploy-config.yaml",
	}}
	volumes := []corev1.Volume{{
		Name: "deploy-config",
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: configRef},
			},
		},
	}}

	// Mount rollback config when a previous version exists.
	// Using Optional=true so the Pod can be scheduled even if rlark-state is absent.
	volumeMounts = append(volumeMounts, corev1.VolumeMount{
		Name:      "rollback-config",
		MountPath: "/etc/rlark/rollback-deploy-config.yaml",
		SubPath:   "rollback-deploy-config.yaml",
	})
	optional := true
	volumes = append(volumes, corev1.Volume{
		Name: "rollback-config",
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: StateStoreName},
				Items: []corev1.KeyToPath{
					{Key: "deploy-config", Path: "rollback-deploy-config.yaml"},
				},
				Optional: &optional,
			},
		},
	})

	// Use a stable job name so that a restarted agent can find the existing job
	// instead of creating a duplicate.
	jobName := "upgrade-" + job.Name
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      jobName,
			Namespace: d.namespace,
			Labels: map[string]string{
				"rlark.io/cluster-upgrade-job": job.Name,
				"rlark.io/cluster":             d.managementCluster,
			},
		},
		Spec: batchv1.JobSpec{
			TTLSecondsAfterFinished: ptr.To(int32(3600)),
			BackoffLimit:            ptr.To(int32(0)),
			// Use 2x the user timeout so that health check failure (which uses
			// half the timeout) still leaves room for rollback before the
			// hard deadline kills the Pod and loses the exit code.
			ActiveDeadlineSeconds: ptr.To(timeout * 2), // 保证 job 不会因 ActiveDeadlineSeconds 而 terminating 拿不到退出码
			Template: corev1.PodTemplateSpec{
				Spec: corev1.PodSpec{
					RestartPolicy:      corev1.RestartPolicyNever,
					ServiceAccountName: "rlark-agent",
					Containers: []corev1.Container{{
						Name:  "upgrade",
						Image: job.Spec.Image,
						Env: []corev1.EnvVar{
							{Name: "TARGET_IMAGE", Value: job.Spec.Image},
							{Name: "ROLLBACK_IMAGE", Value: rollbackImage},
							{Name: "AUTO_ROLLBACK", Value: fmt.Sprintf("%v", autoRollback)},
							{Name: "HEALTH_CHECK_TIMEOUT", Value: fmt.Sprintf("%ds", timeout/2)},
						},
						VolumeMounts: volumeMounts,
					}},
					Volumes: volumes,
				},
			},
		},
	}
}

// ─── ConfigMap-backed StateStore ──────────────────────────────────────────────

// ConfigMapStateStore stores ClusterState as a ConfigMap in the local K8s cluster.
type ConfigMapStateStore struct {
	client    client.Client
	namespace string
	name      string
}

// NewConfigMapStateStore creates a StateStore backed by a ConfigMap.
func NewConfigMapStateStore(c client.Client) *ConfigMapStateStore {
	return &ConfigMapStateStore{
		client:    c,
		namespace: StateStoreNamespace,
		name:      StateStoreName,
	}
}

// Get reads the ConfigMap and returns the extracted ClusterState.
func (s *ConfigMapStateStore) Get(ctx context.Context) (*ClusterState, error) {
	var cm corev1.ConfigMap
	err := s.client.Get(ctx, types.NamespacedName{
		Namespace: s.namespace,
		Name:      s.name,
	}, &cm)
	if err != nil {
		return nil, err // caller checks apierrors.IsNotFound
	}
	return &ClusterState{
		AttemptUID:   cm.Data[clusterupgrade.StockAttemptKey],
		Image:        cm.Data["image"],
		DeployConfig: cm.Data["deploy-config"],
	}, nil
}

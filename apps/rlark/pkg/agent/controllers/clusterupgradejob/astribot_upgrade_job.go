package clusterupgradejob

import (
	"context"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
)

// upgradeJob is the Job that runs the rlark-upgrade image; each driver adds its own executor settings.
func (d *policyDriver) upgradeJob(rollbackImage, configRef string) *batchv1.Job {
	spec := d.child.Spec
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      d.executor.JobName,
			Namespace: StateStoreNamespace,
			Labels: map[string]string{
				"rlark.io/cluster-upgrade-job": d.child.Name,
				"rlark.io/cluster":             d.managementCluster,
			},
		},
		Spec: batchv1.JobSpec{
			TTLSecondsAfterFinished: ptr.To(int32(3600)),
			// A failed health check takes half the timeout. Twice the timeout leaves room for the rollback before the
			// deadline kills the Pod and its exit code is lost.
			ActiveDeadlineSeconds: ptr.To(spec.TimeoutSeconds * 2),
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				RestartPolicy:      corev1.RestartPolicyNever,
				ServiceAccountName: d.executor.ServiceAccount,
				Containers: []corev1.Container{{
					Name:  memberlease.ExecutorContainer,
					Image: spec.Image,
					Env: []corev1.EnvVar{
						{Name: "TARGET_IMAGE", Value: spec.Image},
						{Name: "ROLLBACK_IMAGE", Value: rollbackImage},
						{Name: "AUTO_ROLLBACK", Value: fmt.Sprintf("%v", spec.AutoRollback)},
						{Name: "HEALTH_CHECK_TIMEOUT", Value: fmt.Sprintf("%ds", spec.TimeoutSeconds/2)},
					},
					VolumeMounts: []corev1.VolumeMount{{
						Name: "deploy-config", MountPath: "/etc/rlark/" + deployConfigKey, SubPath: deployConfigKey,
					}},
				}},
				Volumes: []corev1.Volume{{Name: "deploy-config", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: configRef}},
				}}},
			}},
		},
	}
}

// failedJobResult reads only the upgrade container of a Pod owned by this Job.
func (d *policyDriver) failedJobResult(ctx context.Context, job *batchv1.Job) (*JobResult, error) {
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
			if status.Name == memberlease.ExecutorContainer && terminated != nil && (last == nil || terminated.FinishedAt.After(last.FinishedAt.Time)) {
				last = terminated
			}
		}
	}
	if last == nil {
		return &JobResult{Status: JobStatusFailed, ExitCode: -1}, nil
	}
	return &JobResult{Status: JobStatusFailed, ExitCode: last.ExitCode, Message: clusterupgrade.PublicMessage(last.Message)}, nil
}

func upgradeFailureMessage(summary, detail string) string {
	if detail == "" {
		return summary
	}
	return summary + ": " + detail
}

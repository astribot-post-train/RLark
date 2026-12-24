package clusterupgradejob

import (
	"context"
	"fmt"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
)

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

func upgradeFailureMessage(summary, detail string) string {
	if detail == "" {
		return summary
	}
	return summary + ": " + detail
}

package clusterupgradejob

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// handleImagesJobNotFound settles an UpgradeModeImages attempt whose Job is gone by the checkpoint the Job left.
func (r *pullRun) handleImagesJobNotFound(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob) (ctrl.Result, error) {
	verified, err := r.driver.VerifyMissingJobSuccess(ctx, job)
	if err != nil {
		return ctrl.Result{}, err
	}
	if verified {
		return r.handleUpgradeSuccess(ctx, job)
	}
	return r.handleUpgradeFailure(ctx, job, JobResult{
		ExitCode: -1,
		Message:  "the upgrade Job disappeared and its outcome could not be verified for this attempt",
	})
}

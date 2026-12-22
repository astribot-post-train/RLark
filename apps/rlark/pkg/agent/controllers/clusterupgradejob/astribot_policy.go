package clusterupgradejob

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
)

// jobPolicy is the member policy an attempt runs under; nil is the upstream installer.
func (r *pullReconciler) jobPolicy(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob) (*clusterupgrade.JobPolicy, error) {
	if job.Status.Phase == rlarkv1alpha1.ClusterUpgradeJobUpgrading {
		return startedPolicy(job), nil
	}
	policy, err := clusterupgrade.ResolveJobPolicy(ctx, r.c.LocalKubeClient)
	if err != nil {
		return nil, err
	}
	return policy, r.verifyTarget(ctx, job, policy)
}

// startedPolicy is the mode a running Job already selected. Its outcome is read
// even when the member's policy was changed or is temporarily unavailable.
func startedPolicy(job *rlarkv1alpha1.ClusterUpgradeJob) *clusterupgrade.JobPolicy {
	switch job.Status.JobName {
	case clusterupgrade.JobName(string(job.UID)):
		return &clusterupgrade.JobPolicy{}
	case clusterupgrade.LockedStockJobName(string(job.UID)):
		return &clusterupgrade.JobPolicy{Mode: clusterupgrade.DriverStock}
	default:
		return nil
	}
}

// verifyTarget refuses a stock attempt on a cluster that did not declare itself stock, and a managed child whose
// approved cluster is no longer this one.
func (r *pullReconciler) verifyTarget(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob, policy *clusterupgrade.JobPolicy) error {
	stock := policy == nil || policy.Mode == clusterupgrade.DriverStock
	approvedUID := job.Annotations[clusterupgrade.ChildClusterUIDAnnotation]
	if !stock && approvedUID == "" {
		return nil
	}
	var cluster rlarkv1alpha1.Cluster
	if err := r.c.ManagementClient.Get(ctx, client.ObjectKey{Name: r.c.ManagementNamespace}, &cluster); err != nil {
		return fmt.Errorf("verify upgrade cluster: %w", err)
	}
	if stock {
		if err := clusterupgrade.ValidateStockTarget(cluster); err != nil {
			return err
		}
	}
	if approvedUID == "" {
		return nil
	}
	managed := policy != nil && policy.Mode == clusterupgrade.ManagedNodeMode
	optedIn := cluster.Annotations[clusterupgrade.ManagedBatchAnnotation] == "enabled"
	if !managed || !optedIn || approvedUID != string(cluster.UID) {
		return fmt.Errorf("managed upgrade policy or cluster identity does not match the approved child")
	}
	return nil
}

// policyUnreadable reports an error that says nothing about the policy itself: the API server is unreachable, this pass
// is being stopped, or the agent's permissions are not in place yet.
func policyUnreadable(err error) bool {
	return clusterupgrade.TemporaryAPIError(err) || apierrors.IsForbidden(err) || errors.Is(err, context.Canceled)
}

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

// attemptDriver is the driver of one attempt, chosen by the policy it runs under.
func (r *pullReconciler) attemptDriver(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob) (UpgradeDriver, error) {
	policy, err := r.jobPolicy(ctx, job)
	if err != nil {
		return nil, err
	}
	return driverUnder(policy, NewK8sDriver(r.c.LocalKubeClient, r.c.ManagementNamespace), r.c.ManagementClient, job), nil
}

// driverUnder is the driver a member's policy selects.
func driverUnder(policy *clusterupgrade.JobPolicy, upstream *K8sDriver, management client.Reader, child *rlarkv1alpha1.ClusterUpgradeJob) UpgradeDriver {
	uid := string(child.UID)
	if policy.Mode == clusterupgrade.DriverStock {
		return lockedStockDriver{&policyDriver{
			K8sDriver: upstream, policy: *policy, child: child,
			jobName: clusterupgrade.LockedStockJobName(uid), serviceAccount: clusterupgrade.StockJobServiceAccount,
		}}
	}
	return &imagesDriver{management: management, policyDriver: &policyDriver{
		K8sDriver: upstream, policy: *policy, child: child,
		jobName: clusterupgrade.JobName(uid), serviceAccount: clusterupgrade.JobServiceAccount,
	}}
}

// jobPolicy is the member policy an attempt runs under.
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
	if job.Status.JobName == clusterupgrade.LockedStockJobName(string(job.UID)) {
		return &clusterupgrade.JobPolicy{Mode: clusterupgrade.DriverStock}
	}
	return &clusterupgrade.JobPolicy{}
}

// verifyTarget refuses a stock attempt on a cluster that did not declare itself stock, and a managed child whose
// approved cluster is no longer this one.
func (r *pullReconciler) verifyTarget(ctx context.Context, job *rlarkv1alpha1.ClusterUpgradeJob, policy *clusterupgrade.JobPolicy) error {
	stock := policy.Mode == clusterupgrade.DriverStock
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
	managed := policy.Mode == clusterupgrade.ManagedNodeMode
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

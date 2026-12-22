package upgrade

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
)

// plannedTarget is what one cluster's child is created with. A managed child carries the UID of the cluster it was
// approved for.
type plannedTarget struct {
	clusterupgrade.BatchTarget
	annotations map[string]string
}

// ownedChildren sums up the children this UpgradeJob created: the clusters that have one, how many still run, and
// how many managed ones rolled back.
func ownedChildren(job *rlarkv1alpha1.UpgradeJob, children []rlarkv1alpha1.ClusterUpgradeJob) (clusters map[string]struct{}, active int, managedRolledBack int32) {
	clusters = make(map[string]struct{}, len(children))
	for i := range children {
		child := &children[i]
		if !isOwnedUpgradeChild(job, child) {
			continue
		}
		clusters[child.Labels["rlark.io/cluster"]] = struct{}{}
		if isManagedRollback(child) {
			managedRolledBack++
		}
		if !isTerminalPhase(child.Status.Phase) {
			active++
		}
	}
	return clusters, active, managedRolledBack
}

// planTargets plans every cluster that is not settled yet. A cluster that cannot be upgraded is settled too, with a
// TargetRejected condition on the job; rejected says that this pass added one.
func (r *Reconciler) planTargets(ctx context.Context, job *rlarkv1alpha1.UpgradeJob, clusters []string, settled map[string]struct{}) (targets map[string]plannedTarget, rejected bool, err error) {
	for _, condition := range job.Status.Conditions {
		if condition.Type == clusterupgrade.TargetRejected {
			settled[condition.Cluster] = struct{}{}
		}
	}
	targets = make(map[string]plannedTarget, len(clusters))
	plan, planErr := clusterupgrade.ParseBatchPlan(job.Spec)
	for _, name := range clusters {
		if _, done := settled[name]; done {
			continue
		}
		var cluster rlarkv1alpha1.Cluster
		reason := planErr
		if err := r.Get(ctx, client.ObjectKey{Name: name}, &cluster); apierrors.IsNotFound(err) {
			reason = fmt.Errorf("upgrade target cluster %s does not exist", name)
		} else if err != nil {
			return nil, false, fmt.Errorf("read upgrade target %s: %w", name, err)
		}
		if reason == nil {
			targets[name], reason = planTarget(plan, cluster)
		}
		if reason != nil {
			job.Status.Conditions = append(job.Status.Conditions, clusterupgrade.RejectedTargetCondition(name, job.Spec.Image, reason))
			settled[name] = struct{}{}
			rejected = true
		}
	}
	return targets, rejected, nil
}

func planTarget(plan clusterupgrade.BatchPlan, cluster rlarkv1alpha1.Cluster) (plannedTarget, error) {
	batch, err := plan.ForCluster(cluster)
	target := plannedTarget{BatchTarget: batch}
	if batch.Managed {
		target.annotations = map[string]string{clusterupgrade.ChildClusterUIDAnnotation: string(cluster.UID)}
	}
	return target, err
}

func isOwnedUpgradeChild(parent *rlarkv1alpha1.UpgradeJob, child *rlarkv1alpha1.ClusterUpgradeJob) bool {
	owner := metav1.GetControllerOf(child)
	return parent.UID != "" && owner != nil && owner.UID == parent.UID &&
		owner.Kind == "UpgradeJob" && owner.APIVersion == rlarkv1alpha1.GroupVersion.String()
}

func isManagedRollback(child *rlarkv1alpha1.ClusterUpgradeJob) bool {
	return child.Status.Phase == rlarkv1alpha1.ClusterUpgradeJobRolledBack &&
		child.Annotations[clusterupgrade.ChildClusterUIDAnnotation] != ""
}

// Stock follows upstream: successful rollback is tracked separately from failure.
func exceedsFailureTolerance(job *rlarkv1alpha1.UpgradeJob, managedRolledBack int32) bool {
	failed := job.Status.FailedClusters + managedRolledBack
	return job.Status.TotalClusters > 0 && float64(failed)/float64(job.Status.TotalClusters) > job.Spec.Strategy.FailureTolerate
}

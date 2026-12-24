package upgrade

import (
	"context"
	"fmt"
	"maps"
	"slices"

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

// ownedChildren are the children this UpgradeJob created: a label alone does not make one its own.
func ownedChildren(job *rlarkv1alpha1.UpgradeJob, children []rlarkv1alpha1.ClusterUpgradeJob) []rlarkv1alpha1.ClusterUpgradeJob {
	return slices.DeleteFunc(children, func(child rlarkv1alpha1.ClusterUpgradeJob) bool {
		return !metav1.IsControlledBy(&child, job)
	})
}

// managedRollbacks counts the managed children that rolled back.
func managedRollbacks(children []rlarkv1alpha1.ClusterUpgradeJob) int32 {
	var count int32
	for i := range children {
		managed := children[i].Annotations[clusterupgrade.ChildClusterUIDAnnotation] != ""
		if managed && children[i].Status.Phase == rlarkv1alpha1.ClusterUpgradeJobRolledBack {
			count++
		}
	}
	return count
}

// rejectedTargets are the job's conditions of the clusters that could not be upgraded.
func rejectedTargets(job *rlarkv1alpha1.UpgradeJob) []rlarkv1alpha1.UpgradeJobCondition {
	var rejected []rlarkv1alpha1.UpgradeJobCondition
	for _, condition := range job.Status.Conditions {
		if condition.Type == clusterupgrade.TargetRejected {
			rejected = append(rejected, condition)
		}
	}
	return rejected
}

// planTargets plans the child of every cluster that has none and was not rejected. A cluster that cannot be upgraded
// gets a TargetRejected condition on the job; rejected says that this pass added one.
func (r *Reconciler) planTargets(ctx context.Context, job *rlarkv1alpha1.UpgradeJob, clusters []string, existing map[string]struct{}) (targets map[string]plannedTarget, rejected bool, err error) {
	settled := maps.Clone(existing)
	for _, condition := range rejectedTargets(job) {
		settled[condition.Cluster] = struct{}{}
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
		var target plannedTarget
		if reason == nil {
			target, reason = planTarget(plan, cluster)
		}
		if reason != nil {
			job.Status.Conditions = append(job.Status.Conditions, clusterupgrade.RejectedTargetCondition(name, job.Spec.Image, reason))
			settled[name] = struct{}{}
			rejected = true
			continue
		}
		targets[name] = target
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

// Stock follows upstream: successful rollback is tracked separately from failure.
func exceedsFailureTolerance(job *rlarkv1alpha1.UpgradeJob, managedRolledBack int32) bool {
	failed := job.Status.FailedClusters + managedRolledBack
	return job.Status.TotalClusters > 0 && float64(failed)/float64(job.Status.TotalClusters) > job.Spec.Strategy.FailureTolerate
}

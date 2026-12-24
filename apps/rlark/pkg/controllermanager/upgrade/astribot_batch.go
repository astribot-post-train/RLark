package upgrade

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/batchplan"
)

// targetRejected is the type of the condition of a cluster that could not be upgraded.
const targetRejected = "TargetRejected"

// plannedTarget is what one cluster's child is created with. A managed child carries the UID of the cluster it was
// approved for.
type plannedTarget struct {
	cluster string
	batchplan.Target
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
		managed := children[i].Annotations[batchplan.ChildClusterUIDAnnotation] != ""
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
		if condition.Type == targetRejected {
			rejected = append(rejected, condition)
		}
	}
	return rejected
}

// settledClusters are those that have a child or were rejected; active counts the children still at work.
func settledClusters(job *rlarkv1alpha1.UpgradeJob, children []rlarkv1alpha1.ClusterUpgradeJob) (settled map[string]struct{}, active int) {
	settled = map[string]struct{}{}
	for _, condition := range rejectedTargets(job) {
		settled[condition.Cluster] = struct{}{}
	}
	for _, child := range children {
		settled[child.Labels["rlark.io/cluster"]] = struct{}{}
		if !isTerminalPhase(child.Status.Phase) {
			active++
		}
	}
	return settled, active
}

// createNextChildren creates the ClusterUpgradeJobs of the next clusters, as many as the strategy's concurrency leaves.
func (r *Reconciler) createNextChildren(ctx context.Context, job *rlarkv1alpha1.UpgradeJob) error {
	targets, remaining, err := r.nextTargets(ctx, job)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if remaining == 0 {
			break
		}
		child, err := r.childFor(job, target)
		if err != nil {
			return err
		}
		err = r.Create(ctx, child)
		if apierrors.IsAlreadyExists(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("create cluster upgrade job: %w", err)
		}
		remaining--
	}
	return nil
}

func (r *Reconciler) childFor(job *rlarkv1alpha1.UpgradeJob, target plannedTarget) (*rlarkv1alpha1.ClusterUpgradeJob, error) {
	child := &rlarkv1alpha1.ClusterUpgradeJob{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   target.cluster,
			Name:        fmt.Sprintf("%s-%s", job.Name, target.cluster),
			Labels:      map[string]string{"rlark.io/upgrade-job": job.Name, "rlark.io/cluster": target.cluster},
			Annotations: target.annotations,
		},
		Spec: rlarkv1alpha1.ClusterUpgradeJobSpec{
			UpgradeJobName: job.Name,
			Image:          target.ExecutorImage,
			ConfigPatch:    target.DeployConfig,
			TimeoutSeconds: job.Spec.Strategy.TimeoutSeconds,
			AutoRollback:   job.Spec.Strategy.AutoRollback,
		},
	}
	if err := controllerutil.SetControllerReference(job, child, r.Scheme); err != nil {
		return nil, fmt.Errorf("set owner reference: %w", err)
	}
	return child, nil
}

// nextTargets are the clusters whose child is created next, in the job's order, and how many of them may be. There is
// none once the job is over or its failure tolerance is exceeded, nor in a pass that rejects a cluster: the status
// written at the end of that pass counts it against the tolerance first.
func (r *Reconciler) nextTargets(ctx context.Context, job *rlarkv1alpha1.UpgradeJob) (targets []plannedTarget, remaining int, err error) {
	if job.Status.CompletionTime != nil {
		return nil, 0, nil
	}
	clusters, err := r.getTargetClusters(ctx, job)
	if err != nil {
		return nil, 0, fmt.Errorf("get target clusters: %w", err)
	}
	var existing rlarkv1alpha1.ClusterUpgradeJobList
	if err := r.List(ctx, &existing, client.MatchingLabels{"rlark.io/upgrade-job": job.Name}); err != nil {
		return nil, 0, fmt.Errorf("list cluster upgrade jobs: %w", err)
	}
	children := ownedChildren(job, existing.Items)
	if exceedsFailureTolerance(job, managedRollbacks(children)) {
		return nil, 0, nil
	}
	settled, active := settledClusters(job, children)
	targets, rejected, err := r.planTargets(ctx, job, clusters, settled)
	if err != nil || rejected {
		return nil, 0, err
	}
	return targets, max(0, int(job.Spec.Strategy.Concurrency)-active), nil
}

// planTargets plans the child of every cluster that is not settled. A cluster that cannot be upgraded gets a
// TargetRejected condition on the job; rejected says that this pass added one.
func (r *Reconciler) planTargets(ctx context.Context, job *rlarkv1alpha1.UpgradeJob, clusters []string, settled map[string]struct{}) (targets []plannedTarget, rejected bool, err error) {
	for _, name := range clusters {
		if _, done := settled[name]; done {
			continue
		}
		settled[name] = struct{}{}
		target, rejection, err := r.planTarget(ctx, job.Spec, name)
		if err != nil {
			return nil, false, err
		}
		if rejection != nil {
			reason := rejection.Error()
			job.Status.Conditions = append(job.Status.Conditions, rlarkv1alpha1.UpgradeJobCondition{
				Type: targetRejected, Cluster: name, Status: string(rlarkv1alpha1.ClusterUpgradeJobFailed),
				Reason: reason, TargetImage: job.Spec.Image,
			})
			rejected = true
			continue
		}
		targets = append(targets, target)
	}
	return targets, rejected, nil
}

// planTarget plans one cluster's child. rejection says why the cluster cannot be upgraded; err is a failed read, which
// says nothing about the cluster.
func (r *Reconciler) planTarget(ctx context.Context, spec rlarkv1alpha1.UpgradeJobSpec, name string) (target plannedTarget, rejection, err error) {
	var cluster rlarkv1alpha1.Cluster
	err = r.Get(ctx, client.ObjectKey{Name: name}, &cluster)
	if apierrors.IsNotFound(err) {
		return plannedTarget{}, fmt.Errorf("upgrade target cluster %s does not exist", name), nil
	}
	if err != nil {
		return plannedTarget{}, nil, fmt.Errorf("read upgrade target %s: %w", name, err)
	}
	plan, rejection := batchplan.Parse(spec)
	if rejection != nil {
		return plannedTarget{}, rejection, nil
	}
	batch, rejection := plan.ForCluster(cluster)
	if rejection != nil {
		return plannedTarget{}, rejection, nil
	}
	target = plannedTarget{cluster: name, Target: batch}
	if batch.Managed {
		target.annotations = map[string]string{batchplan.ChildClusterUIDAnnotation: string(cluster.UID)}
	}
	return target, nil, nil
}

// Stock follows upstream: successful rollback is tracked separately from failure.
func exceedsFailureTolerance(job *rlarkv1alpha1.UpgradeJob, managedRolledBack int32) bool {
	failed := job.Status.FailedClusters + managedRolledBack
	return job.Status.TotalClusters > 0 && float64(failed)/float64(job.Status.TotalClusters) > job.Spec.Strategy.FailureTolerate
}

// saveStatus writes the job's status when this pass changed it: a write wakes this controller again. The first
// completion time stays.
func (r *Reconciler) saveStatus(ctx context.Context, job *rlarkv1alpha1.UpgradeJob, before *rlarkv1alpha1.UpgradeJobStatus) error {
	slices.SortStableFunc(job.Status.Conditions, func(a, b rlarkv1alpha1.UpgradeJobCondition) int {
		return cmp.Compare(a.Cluster, b.Cluster)
	})
	if before.CompletionTime != nil {
		job.Status.CompletionTime = before.CompletionTime
	}
	if reflect.DeepEqual(*before, job.Status) {
		return nil
	}
	return r.Status().Update(ctx, job)
}

package job

import (
	"context"
	"fmt"
	"slices"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
)

// releaseDelistedTask deletes a Task this Job no longer keeps when it sits in a delisted Cluster whose Agent has lost
// its heartbeat, and takes off the Agent's cleanup finalizer for it. No Agent will stop that Task or drop the
// finalizer, so waiting for either would hold the Job's every later spec change forever. A delisted Cluster whose
// Agent still answers keeps the usual path, so its Agent cleans the workload up. It reports whether it released.
func (r *Reconciler) releaseDelistedTask(ctx context.Context, task *rlarkv1alpha1.Task) (bool, error) {
	var clusters rlarkv1alpha1.ClusterList
	if err := r.List(ctx, &clusters); err != nil {
		return false, fmt.Errorf("list Clusters for Task %s/%s: %w", task.Namespace, task.Name, err)
	}
	agentGone := slices.ContainsFunc(clusters.Items, func(cluster rlarkv1alpha1.Cluster) bool {
		return cluster.Spec.AgentNamespace == task.Namespace && cluster.Spec.Delisted &&
			!apimeta.IsStatusConditionTrue(cluster.Status.Conditions, rlarkv1alpha1.ConditionTypeAgentConnected)
	})
	if !agentGone {
		return false, nil
	}
	before := task.DeepCopy()
	if controllerutil.RemoveFinalizer(task, common.TaskAgentCleanupFinalizer) {
		if err := r.Patch(ctx, task, client.MergeFrom(before)); err != nil {
			return false, fmt.Errorf("release Task %s/%s of a delisted Cluster: %w", task.Namespace, task.Name, err)
		}
	}
	if task.DeletionTimestamp.IsZero() {
		if err := client.IgnoreNotFound(r.Delete(ctx, task)); err != nil {
			return false, fmt.Errorf("delete Task %s/%s of a delisted Cluster: %w", task.Namespace, task.Name, err)
		}
	}
	return true, nil
}

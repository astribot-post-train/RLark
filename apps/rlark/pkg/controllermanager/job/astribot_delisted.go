package job

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
)

// releaseDelistedTask deletes a Task this Job no longer keeps when it sits in a delisted Cluster, and takes off the
// Agent's cleanup finalizer for it. A delisted Cluster's Agent no longer answers, so the Task would never report
// Stopped nor lose that finalizer: waiting for either would hold the Job's every later spec change forever.
// It reports whether the Task was in a delisted Cluster.
func (r *Reconciler) releaseDelistedTask(ctx context.Context, task *rlarkv1alpha1.Task) (bool, error) {
	var clusters rlarkv1alpha1.ClusterList
	if err := r.List(ctx, &clusters); err != nil {
		return false, fmt.Errorf("list Clusters for Task %s/%s: %w", task.Namespace, task.Name, err)
	}
	delisted := false
	for i := range clusters.Items {
		delisted = delisted || (clusters.Items[i].Spec.AgentNamespace == task.Namespace && clusters.Items[i].Spec.Delisted)
	}
	if !delisted {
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

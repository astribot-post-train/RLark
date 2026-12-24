package job

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
)

// placeTask keeps a Task that already exists in its cluster while that cluster still has Nodes its template
// selects: the devices a running Task uses, a cordon or a Node's health decide where a new Task goes, not where
// this one is. A Task a drain stopped and a per-node Task are placed as before. A run-once Task that ended stays with
// its result, also when the Nodes are gone or a drain marked it while it ran: placed anew it would run again.
func (r *Reconciler) placeTask(ctx context.Context, job *rlarkv1alpha1.Job, t *rlarkv1alpha1.JobTaskTemplate) (string, error) {
	tasks, err := r.findOwnedTasksByTemplate(ctx, job)
	if err != nil {
		return "", err
	}
	task := tasks[t.Name]
	if task != nil && taskapi.RunOnceFinished(task) {
		return task.Namespace, nil
	}
	if task == nil || taskStoppedByDrain(task) || t.Placement.PerNode {
		return r.resolveTaskNamespace(ctx, t)
	}
	var nodes rlarkv1alpha1.NodeList
	if err := r.List(ctx, &nodes, client.InNamespace(task.Namespace)); err != nil {
		return "", fmt.Errorf("list Nodes of Task %s/%s: %w", task.Namespace, task.Name, err)
	}
	for i := range nodes.Items {
		if nodeMatchesSelector(&nodes.Items[i], t.Placement.NodeSelector) {
			return task.Namespace, nil
		}
	}
	return r.resolveTaskNamespace(ctx, t)
}

// declaredCategory is a category an administrator set on the management Node; it goes before what the node reports.
func declaredCategory(node *rlarkv1alpha1.Node, key string) (string, bool) {
	if !rlarkv1alpha1.IsNodeCategoryKey(key) {
		return "", false
	}
	value, declared := node.Annotations[key]
	return value, declared
}

package job

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/util/sets"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
)

// perNodeReplicas: a per-node Task counts 0 replicas. Its number of instances follows the members of its class of
// nodes; a Ray head cannot wait for a number that changes, and per-node instances have no stable rank.
const perNodeReplicas = 0

// resolvePerNodeNamespace: a per-node Task is one DaemonSet in one cluster, so it goes to the
// cluster its class of nodes is in. Every matching Node counts, whatever
// its phase or its cluster's state: a node that is offline or cordoned is
// still in the class, and its going away must not move the Task.
func (r *Reconciler) resolvePerNodeNamespace(ctx context.Context, t *rlarkv1alpha1.JobTaskTemplate) (string, error) {
	for key, value := range t.Placement.NodeSelector {
		_, err := labels.NewRequirement(key, selection.In, strings.Split(value, ","))
		if err != nil {
			return "", fmt.Errorf("nodeSelector of per-node Task template %q: %w", t.Name, err)
		}
	}
	var nodeList rlarkv1alpha1.NodeList
	if err := r.List(ctx, &nodeList); err != nil {
		return "", fmt.Errorf("list Nodes matching selector for Task template %q: %w", t.Name, err)
	}
	namespaces := sets.New[string]()
	for _, node := range nodeList.Items {
		if nodeMatchesSelector(&node, t.Placement.NodeSelector) {
			namespaces.Insert(node.Namespace)
		}
	}
	switch len(namespaces) {
	case 0:
		return "", fmt.Errorf("no Nodes match selector for per-node Task template %q", t.Name)
	case 1:
		return namespaces.UnsortedList()[0], nil
	default:
		return "", fmt.Errorf("selector of per-node Task template %q matches Nodes of %d clusters; a per-node Task runs in one cluster, so narrow its nodeSelector to one", t.Name, len(namespaces))
	}
}

// validatePerNodeTemplate checks a template's per-node placement against its carrier.
func validatePerNodeTemplate(template *rlarkv1alpha1.JobTaskTemplate, path string) error {
	carrier := template.Workload.Carrier
	daemonSet := carrier.Type == taskapi.CarrierTypeKubernetesDaemonSet
	if !template.Placement.PerNode {
		if daemonSet {
			return fmt.Errorf("%s.workload.carrier %s requires placement.perNode", path, taskapi.CarrierTypeKubernetesDaemonSet)
		}
		return nil
	}
	if len(template.Placement.NodeSelector) == 0 {
		return fmt.Errorf("%s.placement.perNode requires placement.nodeSelector to name the class of nodes", path)
	}
	// The head is the one instance the Job's other Tasks reach; a per-node Task has one instance per node.
	if template.Head {
		return fmt.Errorf("%s.head must be false for a per-node Task", path)
	}
	perNodeCarrier := daemonSet && carrier.Version == taskapi.CarrierVersionKubernetesV1
	if template.Runtime.Kind == rlarkv1alpha1.RuntimeKindKubernetes && !perNodeCarrier {
		return fmt.Errorf("%s.workload.carrier must be %s %s for a per-node Task", path, taskapi.CarrierTypeKubernetesDaemonSet, taskapi.CarrierVersionKubernetesV1)
	}
	if daemonSet {
		if _, err := taskapi.DecodeKubernetesDaemonSetCarrierParameters(carrier.Parameters); err != nil {
			return fmt.Errorf("%s.workload.carrier.parameters: %w", path, err)
		}
	}
	return nil
}

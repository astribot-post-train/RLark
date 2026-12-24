// Package clusteragent finds the cluster Agent that a member runs and reads the command line it was given.
package clusteragent

import (
	"context"
	"fmt"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apps "k8s.io/client-go/kubernetes/typed/apps/v1"
	"k8s.io/utils/ptr"
)

// Find returns the cluster's Agent, whatever it was named when it was installed: the one Deployment whose container
// runs the Agent in its cluster mode (--mode=cluster), and that container's index.
func Find(ctx context.Context, deployments apps.DeploymentInterface) (*appsv1.Deployment, int, error) {
	list, err := deployments.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, 0, err
	}
	var found []*appsv1.Deployment
	at := 0
	for i := range list.Items {
		for c, container := range list.Items[i].Spec.Template.Spec.Containers {
			if RunsMode(container, "cluster") {
				found, at = append(found, &list.Items[i]), c
			}
		}
	}
	if len(found) != 1 {
		return nil, 0, fmt.Errorf("%d Deployments of %s run the agent with --mode=cluster; a cluster has one", len(found), apis.Namespace)
	}
	return found[0], at, nil
}

// RunsMode reports that the container runs the Agent in mode.
func RunsMode(container corev1.Container, mode string) bool {
	return Argument(slices.Concat(container.Command, container.Args), "--mode") == mode
}

// ReplicasSettled reports that every replica is of the current template and ready.
func ReplicasSettled(deployment *appsv1.Deployment) bool {
	status, replicas := deployment.Status, ptr.Deref(deployment.Spec.Replicas, 1)
	return status.ObservedGeneration >= deployment.Generation &&
		status.UpdatedReplicas == replicas && status.ReadyReplicas == replicas && status.Replicas == replicas
}

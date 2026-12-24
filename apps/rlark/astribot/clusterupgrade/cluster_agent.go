package clusterupgrade

import (
	"context"
	"fmt"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apps "k8s.io/client-go/kubernetes/typed/apps/v1"
	"k8s.io/utils/ptr"
)

// ClusterAgent is the cluster's Agent, whatever it was named when it was installed: the one Deployment whose container
// runs the Agent in its cluster mode (--mode=cluster), and that container's index.
func ClusterAgent(ctx context.Context, deployments apps.DeploymentInterface) (*appsv1.Deployment, int, error) {
	list, err := deployments.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, 0, err
	}
	var found []*appsv1.Deployment
	at := 0
	for i := range list.Items {
		for c, container := range list.Items[i].Spec.Template.Spec.Containers {
			if runsMode(container, "cluster") {
				found, at = append(found, &list.Items[i]), c
			}
		}
	}
	if len(found) != 1 {
		return nil, 0, fmt.Errorf("%d Deployments of %s run the agent with --mode=cluster; a cluster has one", len(found), Namespace)
	}
	return found[0], at, nil
}

func runsMode(container corev1.Container, mode string) bool {
	return Argument(slices.Concat(container.Command, container.Args), "--mode") == mode
}

// Argument is the value of the flag name in args, given as name=value or as name value; "" unless it is given exactly
// once.
func Argument(args []string, name string) string {
	_, value := argument(args, name)
	return value
}

// SetArgument gives the flag name in args another value, in the form it is given; false when it is not given exactly
// once.
func SetArgument(args []string, name, value string) bool {
	at, _ := argument(args, name)
	if at < 0 {
		return false
	}
	if strings.HasPrefix(args[at], name+"=") {
		value = name + "=" + value
	}
	args[at] = value
	return true
}

// argument is where args hold the flag's value, and the value; the index is -1 unless the flag is given exactly once.
func argument(args []string, name string) (int, string) {
	index, value := -1, ""
	for i, arg := range args {
		at, candidate := i, ""
		if joined, found := strings.CutPrefix(arg, name+"="); found {
			candidate = joined
		} else if arg == name && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
			at, candidate = i+1, args[i+1]
		} else {
			continue
		}
		if index >= 0 {
			return -1, ""
		}
		index, value = at, candidate
	}
	return index, value
}

// ReplicasSettled reports that every replica is of the current template and ready.
func ReplicasSettled(deployment *appsv1.Deployment) bool {
	status, replicas := deployment.Status, ptr.Deref(deployment.Spec.Replicas, 1)
	return status.ObservedGeneration >= deployment.Generation &&
		status.UpdatedReplicas == replicas && status.ReadyReplicas == replicas && status.Replicas == replicas
}

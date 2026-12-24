package clusterupgrade

import (
	"context"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apps "k8s.io/client-go/kubernetes/typed/apps/v1"
	"k8s.io/utils/ptr"
)

// AgentContainer is the container of a Deployment that runs the cluster Agent.
type AgentContainer struct {
	Deployment *appsv1.Deployment
	Container  *corev1.Container
}

// ClusterAgents finds the cluster Agent by what it runs (--mode=cluster),
// whatever its Deployment was named when it was installed. A member has one.
func ClusterAgents(ctx context.Context, deployments apps.DeploymentInterface) ([]AgentContainer, error) {
	list, err := deployments.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var agents []AgentContainer
	for i := range list.Items {
		deployment := &list.Items[i]
		for c := range deployment.Spec.Template.Spec.Containers {
			if container := &deployment.Spec.Template.Spec.Containers[c]; runsMode(container, "cluster") {
				agents = append(agents, AgentContainer{Deployment: deployment, Container: container})
			}
		}
	}
	return agents, nil
}

func runsMode(container *corev1.Container, mode string) bool {
	argument, found := FindArgument(slices.Concat(container.Command, container.Args), "--mode")
	return found && !argument.Repeated && argument.Value == mode
}

// Argument is the first use of a flag in a container's arguments, which give it
// as name=value or as name value.
type Argument struct {
	Value    string
	Repeated bool
	index    int
	prefix   string
}

func FindArgument(args []string, name string) (Argument, bool) {
	var uses []Argument
	for i, arg := range args {
		if value, joined := strings.CutPrefix(arg, name+"="); joined {
			uses = append(uses, Argument{Value: value, index: i, prefix: name + "="})
		} else if arg == name && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
			uses = append(uses, Argument{Value: args[i+1], index: i + 1})
		}
	}
	if len(uses) == 0 {
		return Argument{}, false
	}
	uses[0].Repeated = len(uses) > 1
	return uses[0], true
}

// Set gives the flag another value in the args it was found in, in the form it
// has there.
func (a Argument) Set(args []string, value string) { args[a.index] = a.prefix + value }

// ReplicasSettled reports that every replica is of the current template and ready.
func ReplicasSettled(deployment *appsv1.Deployment) bool {
	status, replicas := deployment.Status, ptr.Deref(deployment.Spec.Replicas, 1)
	return status.ObservedGeneration >= deployment.Generation &&
		status.UpdatedReplicas == replicas && status.ReadyReplicas == replicas && status.Replicas == replicas
}

package clusterupgrade

import (
	"context"
	"errors"
	"fmt"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	apps "k8s.io/client-go/kubernetes/typed/apps/v1"
	"k8s.io/utils/ptr"
)

// DeploymentTarget identifies the exact workload and the fields an image-only
// upgrade may change. It is persisted before mutation by the upgrade executor.
type DeploymentTarget struct {
	Name      string
	UID       types.UID
	Container string
	Before    Images
}

var ErrTargetChanged = errors.New("cluster Agent target changed during the upgrade")

func ReadDeploymentTarget(ctx context.Context, deployments apps.DeploymentInterface) (DeploymentTarget, error) {
	agents, err := ClusterAgents(ctx, deployments)
	if err != nil {
		return DeploymentTarget{}, err
	}
	if len(agents) == 0 {
		return DeploymentTarget{}, errors.New("cluster Agent Deployment not found")
	}
	deployment, container := agents[0].Deployment, agents[0].Container
	if len(agents) > 1 || deployment.DeletionTimestamp != nil {
		return DeploymentTarget{}, errors.New("cannot identify exactly one current cluster Agent Deployment")
	}
	tools, found := FindArgument(container.Args, "--image")
	if !found || tools.Repeated || tools.Value == "" {
		return DeploymentTarget{}, errors.New("cannot identify the current cluster Agent and tools images")
	}
	return DeploymentTarget{deployment.Name, deployment.UID, container.Name, Images{Agent: container.Image, Tools: tools.Value}}, nil
}

// replaceImages updates only the Agent container image and its tools
// argument. Passing the snapshot and target in reverse performs rollback.
func (e Executor) replaceImages(ctx context.Context, target DeploymentTarget, from, to Images) error {
	deployment, err := e.Deployments.Get(ctx, target.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	container, tools, err := targetContainer(deployment, target)
	if err != nil {
		return err
	}
	if !runsMode(container, "cluster") {
		return ErrTargetChanged
	}
	live := Images{Agent: container.Image, Tools: tools.Value}
	if live == to {
		return nil
	}
	if live != from {
		return ErrTargetChanged
	}
	container.Image = to.Agent
	tools.Set(container.Args, to.Tools)
	if err := e.CheckLease(ctx); err != nil {
		return fmt.Errorf("check cluster upgrade lease before writing Agent: %w", err)
	}
	_, err = e.Deployments.Update(ctx, deployment, metav1.UpdateOptions{})
	return err
}

// targetContainer finds the original workload's target container and its tools
// image argument.
func targetContainer(deployment *appsv1.Deployment, target DeploymentTarget) (*corev1.Container, Argument, error) {
	containers := deployment.Spec.Template.Spec.Containers
	at := slices.IndexFunc(containers, func(container corev1.Container) bool { return container.Name == target.Container })
	if deployment.UID != target.UID || deployment.DeletionTimestamp != nil || at < 0 {
		return nil, Argument{}, ErrTargetChanged
	}
	tools, found := FindArgument(containers[at].Args, "--image")
	if !found || tools.Repeated {
		return nil, Argument{}, ErrTargetChanged
	}
	return &containers[at], tools, nil
}

// DeploymentAtTarget checks the original workload identity, image pair, and rollout status.
func DeploymentAtTarget(deployment *appsv1.Deployment, target DeploymentTarget, images Images) (bool, error) {
	container, tools, err := targetContainer(deployment, target)
	if err != nil {
		return false, err
	}
	if (Images{Agent: container.Image, Tools: tools.Value}) != images {
		return false, ErrTargetChanged
	}
	replicas := ptr.Deref(deployment.Spec.Replicas, 1)
	return replicas > 0 && deployment.Status.AvailableReplicas == replicas && ReplicasSettled(deployment), nil
}

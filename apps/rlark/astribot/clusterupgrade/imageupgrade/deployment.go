package imageupgrade

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusteragent"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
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
	Before    clusterupgrade.Images
}

func ReadDeploymentTarget(ctx context.Context, deployments apps.DeploymentInterface) (DeploymentTarget, error) {
	deployment, at, err := clusteragent.Find(ctx, deployments)
	if err != nil {
		return DeploymentTarget{}, err
	}
	if deployment.DeletionTimestamp != nil {
		return DeploymentTarget{}, errors.New("the cluster Agent Deployment is being deleted")
	}
	container := deployment.Spec.Template.Spec.Containers[at]
	images := containerImages(container)
	if images.Tools == "" {
		return DeploymentTarget{}, errors.New("cannot identify the current cluster Agent and tools images")
	}
	return DeploymentTarget{deployment.Name, deployment.UID, container.Name, images}, nil
}

// replaceImages updates only the Agent container image and its tools
// argument. Passing the snapshot and target in reverse performs rollback.
func (e Executor) replaceImages(ctx context.Context, target DeploymentTarget, from, to clusterupgrade.Images) error {
	deployment, err := e.Deployments.Get(ctx, target.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	selected, live, err := liveImages(deployment, target)
	if err != nil {
		return err
	}
	if !clusteragent.RunsMode(*selected, "cluster") {
		return clusterupgrade.ErrTargetChanged
	}
	if live == to {
		return nil
	}
	if live != from {
		return clusterupgrade.ErrTargetChanged
	}
	selected.Image = to.Agent
	// The live images equal from, whose tools image is never empty: the argument is there.
	clusteragent.SetArgument(selected.Args, "--image", to.Tools)
	if err := e.Checkpoints.CheckLease(ctx); err != nil {
		return fmt.Errorf("check cluster upgrade lease before writing Agent: %w", err)
	}
	_, err = e.Deployments.Update(ctx, deployment, metav1.UpdateOptions{})
	return err
}

// liveImages finds the original workload's target container and the image
// pair it currently declares.
func liveImages(deployment *appsv1.Deployment, target DeploymentTarget) (*corev1.Container, clusterupgrade.Images, error) {
	containers := deployment.Spec.Template.Spec.Containers
	at := slices.IndexFunc(containers, func(container corev1.Container) bool { return container.Name == target.Container })
	if deployment.UID != target.UID || deployment.DeletionTimestamp != nil || at < 0 {
		return nil, clusterupgrade.Images{}, clusterupgrade.ErrTargetChanged
	}
	return &containers[at], containerImages(containers[at]), nil
}

func containerImages(container corev1.Container) clusterupgrade.Images {
	return clusterupgrade.Images{Agent: container.Image, Tools: clusteragent.Argument(container.Args, "--image")}
}

// DeploymentAtTarget checks the original workload identity, image pair, and rollout status.
func DeploymentAtTarget(deployment *appsv1.Deployment, target DeploymentTarget, images clusterupgrade.Images) (bool, error) {
	_, live, err := liveImages(deployment, target)
	if err != nil || live != images {
		return false, clusterupgrade.ErrTargetChanged
	}
	replicas := ptr.Deref(deployment.Spec.Replicas, 1)
	return replicas > 0 && deployment.Status.AvailableReplicas == replicas && clusteragent.ReplicasSettled(deployment), nil
}

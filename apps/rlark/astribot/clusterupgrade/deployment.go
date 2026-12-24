package clusterupgrade

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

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
			if runsClusterMode(container) {
				found, at = append(found, &list.Items[i]), c
			}
		}
	}
	if len(found) != 1 {
		return nil, 0, fmt.Errorf("%d Deployments of %s run the agent with --mode=cluster; a cluster has one", len(found), Namespace)
	}
	return found[0], at, nil
}

func runsClusterMode(container corev1.Container) bool {
	return Argument(slices.Concat(container.Command, container.Args), "--mode") == "cluster"
}

func ReadDeploymentTarget(ctx context.Context, deployments apps.DeploymentInterface) (DeploymentTarget, error) {
	deployment, at, err := ClusterAgent(ctx, deployments)
	if err != nil {
		return DeploymentTarget{}, err
	}
	if deployment.DeletionTimestamp != nil {
		return DeploymentTarget{}, errors.New("the cluster Agent Deployment is being deleted")
	}
	container := deployment.Spec.Template.Spec.Containers[at]
	images := Images{Agent: container.Image, Tools: Argument(container.Args, "--image")}
	if images.Agent == "" || images.Tools == "" {
		return DeploymentTarget{}, errors.New("cannot identify the current cluster Agent and tools images")
	}
	return DeploymentTarget{deployment.Name, deployment.UID, container.Name, images}, nil
}

// WriteDeploymentImages updates only the Agent container image and its tools
// argument. Passing the snapshot and target in reverse performs rollback.
func WriteDeploymentImages(ctx context.Context, deployments apps.DeploymentInterface, target DeploymentTarget, from, to Images, checkLease func(context.Context) error) error {
	deployment, err := deployments.Get(ctx, target.Name, metav1.GetOptions{})
	if err != nil {
		return err
	}
	selected, live, err := liveImages(deployment, target)
	if err != nil {
		return err
	}
	if !runsClusterMode(*selected) {
		return ErrTargetChanged
	}
	if live == to {
		return nil
	}
	if live != from {
		return ErrTargetChanged
	}
	selected.Image = to.Agent
	SetArgument(selected.Args, "--image", to.Tools)
	if err := checkLease(ctx); err != nil {
		return fmt.Errorf("check cluster upgrade lease before writing Agent: %w", err)
	}
	_, err = deployments.Update(ctx, deployment, metav1.UpdateOptions{})
	return err
}

// liveImages finds the original workload's target container and the image
// pair it currently declares.
func liveImages(deployment *appsv1.Deployment, target DeploymentTarget) (*corev1.Container, Images, error) {
	containers := deployment.Spec.Template.Spec.Containers
	at := slices.IndexFunc(containers, func(container corev1.Container) bool { return container.Name == target.Container })
	if deployment.UID != target.UID || deployment.DeletionTimestamp != nil || at < 0 {
		return nil, Images{}, ErrTargetChanged
	}
	index, tools := argument(containers[at].Args, "--image")
	if index < 0 {
		return nil, Images{}, ErrTargetChanged
	}
	return &containers[at], Images{Agent: containers[at].Image, Tools: tools}, nil
}

// DeploymentAtTarget checks the original workload identity, image pair, and rollout status.
func DeploymentAtTarget(deployment *appsv1.Deployment, target DeploymentTarget, images Images) (bool, error) {
	_, live, err := liveImages(deployment, target)
	if err != nil || live != images {
		return false, ErrTargetChanged
	}
	return DeploymentReady(deployment), nil
}

func DeploymentReady(deployment *appsv1.Deployment) bool {
	replicas := ptr.Deref(deployment.Spec.Replicas, 1)
	return replicas > 0 && deployment.Status.ObservedGeneration >= deployment.Generation &&
		deployment.Status.UpdatedReplicas == replicas &&
		deployment.Status.ReadyReplicas == replicas &&
		deployment.Status.AvailableReplicas == replicas &&
		deployment.Status.Replicas == replicas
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

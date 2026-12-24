package release

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
)

// setAgents writes each cluster's agent, one cluster at a time: the next only once this one's agent is ready.
func (r *Run) setAgents(ctx context.Context, _ State) error {
	for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		member, want := r.Site.Members[name], r.Desired.Clusters[name]
		var deployment string
		// The Deployment's controller writes its status meanwhile: a write that conflicts reads it anew.
		if err := r.retryWrite(ctx, func() (err error) {
			deployment, err = setAgent(ctx, member, want, r.memberLease(name))
			return err
		}); err != nil {
			return fmt.Errorf("cluster %s: %w", name, err)
		}
		if err := r.wait(ctx, "cluster-agents: cluster "+name, r.Timeout, func() (string, error) {
			return deploymentSettled(ctx, member, agentNamespace, deployment, want.Agent)
		}); err != nil {
			return fmt.Errorf("cluster %s: %w", name, err)
		}
	}
	return nil
}

// agentReadyPort is where the cluster agent answers /readyz.
const agentReadyPort = 10382

// The cluster agent's metrics and pprof, on its node's loopback only (it runs on the host network), and the memory
// it may hold: past the limit the agent is restarted instead of starving the node's workloads.
const (
	agentMetricsAddress = "127.0.0.1:10381"
	agentMemoryLimit    = "4Gi"
	agentMemoryRequest  = "256Mi"
)

// agentShape is what setAgent states of the agent besides its images, as Read reads it back.
var agentShape = agentShapeOf(agentMemoryLimit, agentMetricsAddress)

func agentShapeOf(memoryLimit, metrics string) string {
	return fmt.Sprintf("memory limit %s, metrics %s", memoryLimit, metrics)
}

// setAgent gives the cluster agent its image, the tools it hands to Tasks, its readiness probe and its shape. The
// agent is one Pod on its node's network: the one before goes before the next comes, or the two want the same ports.
// It returns the agent's Deployment's name.
func setAgent(ctx context.Context, member kubernetes.Interface, want ClusterState, check func(context.Context) error) (string, error) {
	deployment, at, err := clusterAgent(ctx, member)
	if err != nil {
		return "", err
	}
	container := &deployment.Spec.Template.Spec.Containers[at]
	container.Image = want.Agent
	container.Args = setArgument(container.Args, "--image", want.Tools, false)
	container.Args = setArgument(container.Args, "--metrics-bind-address", agentMetricsAddress, true)
	container.Resources.Requests = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(agentMemoryRequest)}
	container.Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(agentMemoryLimit)}
	container.ReadinessProbe = &corev1.Probe{
		ProbeHandler:  corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/readyz", Port: intstr.FromInt32(agentReadyPort)}},
		PeriodSeconds: 5, TimeoutSeconds: 3, FailureThreshold: 3,
	}
	if deployment.Spec.Template.Spec.HostNetwork {
		deployment.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	}
	if err := check(ctx); err != nil {
		return "", err
	}
	_, err = member.AppsV1().Deployments(agentNamespace).Update(ctx, deployment, metav1.UpdateOptions{})
	return deployment.Name, err
}

// clusterAgentOwners are the cluster agents' Deployments, each named as it was when it was installed.
func clusterAgentOwners(current State) []string {
	var owners []string
	for _, cluster := range current.Clusters {
		owners = append(owners, agentNamespace+"/"+cluster.AgentDeployment)
	}
	return owners
}

// clusterAgent is the cluster's agent, whatever it was named when it was installed: the Deployment of
// rlark-system whose container runs the agent in its cluster mode (--mode=cluster), and that container's index.
func clusterAgent(ctx context.Context, member kubernetes.Interface) (*appsv1.Deployment, int, error) {
	deployments, err := member.AppsV1().Deployments(agentNamespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, 0, err
	}
	var found []*appsv1.Deployment
	at := 0
	for i := range deployments.Items {
		for c, container := range deployments.Items[i].Spec.Template.Spec.Containers {
			if runsInClusterMode(slices.Concat(container.Command, container.Args)) {
				found, at = append(found, &deployments.Items[i]), c
			}
		}
	}
	if len(found) != 1 {
		return nil, 0, fmt.Errorf("%d Deployments of %s run the agent with --mode=cluster; a cluster has one", len(found), agentNamespace)
	}
	return found[0], at, nil
}

// argument is the value of the flag name in args, given as name=value or as name value.
func argument(args []string, name string) string {
	for i, arg := range args {
		if value, found := strings.CutPrefix(arg, name+"="); found {
			return value
		} else if arg == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// setArgument gives the flag name in args value, in the form it is given; when appendMissing is true and name is
// absent, it appends name=value.
func setArgument(args []string, name, value string, appendMissing bool) []string {
	for i, arg := range args {
		if strings.HasPrefix(arg, name+"=") {
			args[i] = name + "=" + value
			return args
		} else if arg == name && i+1 < len(args) {
			args[i+1] = value
			return args
		}
	}
	if appendMissing {
		return append(args, name+"="+value)
	}
	return args
}

func runsInClusterMode(args []string) bool {
	for i, arg := range args {
		if arg == "--mode=cluster" || arg == "--mode" && i+1 < len(args) && args[i+1] == "cluster" {
			return true
		}
	}
	return false
}

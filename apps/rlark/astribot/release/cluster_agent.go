package release

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/constants"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
)

func (r *Run) agentChanges(_ context.Context, current State) ([]Change, error) {
	var changes []Change
	for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		now, want := current.Clusters[name], r.Desired.Clusters[name]
		changed("cluster-agents", name+" agent", now.Agent, want.Agent, &changes)
		changed("cluster-agents", name+" agent --image", now.Tools, want.Tools, &changes)
		changed("cluster-agents", name+" agent shape", now.agentShape, agentShape, &changes)
	}
	return changes, nil
}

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

// The memory the cluster agent may hold: past the limit it is restarted instead of starving the node's workloads.
const (
	agentMemoryLimit   = "4Gi"
	agentMemoryRequest = "256Mi"
)

const metricsFlag = "--metrics-bind-address"

// agentMetricsAddress is the cluster agent's metrics and pprof, on its node's loopback only: it runs on the host network.
var agentMetricsAddress = fmt.Sprintf("127.0.0.1:%d", constants.AgentMetricsPort)

// agentShape is what setAgent states of the agent besides its images, as Read reads it back.
var agentShape = agentShapeOf(agentMemoryLimit, agentMetricsAddress)

func agentShapeOf(memoryLimit, metrics string) string {
	return fmt.Sprintf("memory limit %s, metrics %s", memoryLimit, metrics)
}

// setAgent gives the cluster agent its image, the tools it hands to Tasks, its readiness probe and its shape. The
// agent is one Pod on its node's network: the one before goes before the next comes, or the two want the same ports.
// It returns the agent's Deployment's name.
func setAgent(ctx context.Context, member kubernetes.Interface, want ClusterState, check func(context.Context) error) (string, error) {
	deployments := member.AppsV1().Deployments(agentNamespace)
	deployment, at, err := clusterupgrade.ClusterAgent(ctx, deployments)
	if err != nil {
		return "", err
	}
	container := &deployment.Spec.Template.Spec.Containers[at]
	container.Image = want.Agent
	clusterupgrade.SetArgument(container.Args, "--image", want.Tools)
	if !clusterupgrade.SetArgument(container.Args, metricsFlag, agentMetricsAddress) {
		container.Args = append(container.Args, metricsFlag+"="+agentMetricsAddress)
	}
	container.Resources.Requests = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(agentMemoryRequest)}
	container.Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(agentMemoryLimit)}
	container.ReadinessProbe = &corev1.Probe{
		ProbeHandler:  corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/readyz", Port: intstr.FromInt32(constants.AgentProbePort)}},
		PeriodSeconds: 5, TimeoutSeconds: 3, FailureThreshold: 3,
	}
	if deployment.Spec.Template.Spec.HostNetwork {
		deployment.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	}
	if err := check(ctx); err != nil {
		return "", err
	}
	_, err = deployments.Update(ctx, deployment, metav1.UpdateOptions{})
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

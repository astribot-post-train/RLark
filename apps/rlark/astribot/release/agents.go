package release

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
)

// stationAgentChanges are the Station agents' images and pull account, and with a tree the retired namespaces the
// clusters still have and every field of a Station DaemonSet that differs from what the tree states.
func (r *Run) stationAgentChanges(ctx context.Context, current State) ([]Change, error) {
	const stage = "station-agents"
	changes := Changes(stage, current, r.Desired)
	if r.Tree == nil {
		return changes, nil
	}
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		retired, err := r.retired(ctx, cluster)
		if err != nil {
			return nil, err
		}
		for _, name := range retired {
			changes = append(changes, Change{Stage: stage, What: cluster + " namespace " + name, From: "present"})
		}
		for _, name := range StationDaemonSets {
			has, made, err := r.stationDaemonSet(ctx, cluster, name)
			if err != nil {
				return nil, err
			}
			if has == nil {
				continue
			}
			// What the cluster's API server makes of it, so that what it fills in is no difference.
			served, err := r.Site.Members[cluster].AppsV1().DaemonSets(stationNamespace).Update(ctx, made, metav1.UpdateOptions{DryRun: []string{metav1.DryRunAll}})
			if err != nil {
				return nil, fmt.Errorf("cluster %s: DaemonSet %s as the tree states it: %w", cluster, name, err)
			}
			for _, differs := range differences(stationDaemonSetView(has), stationDaemonSetView(served), true) {
				// The images and the pull account are the lines above.
				if !strings.HasSuffix(differs.path, "].image") && !strings.Contains(differs.path, ".imagePullSecrets") {
					changes = append(changes, Change{Stage: stage, What: cluster + " DaemonSet " + name + " " + differs.path, From: differs.from, To: differs.to})
				}
			}
		}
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

// setNodeAgents changes each cluster's declared node agent image, which its cluster agent rolls out.
func (r *Run) setNodeAgents(ctx context.Context, current State) error {
	clusters := r.Site.Management.Resource(clusterGVR)
	for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		now, target := current.Clusters[name], r.Desired.Clusters[name].NodeAgent
		if now.NodeAgent == target {
			continue
		}
		change := nodeagent.ImageChange{Cluster: name, UID: now.clusterUID, From: now.NodeAgent, To: target}
		if err := r.retryWrite(ctx, func() error {
			return nodeagent.ChangeDeclaredImage(ctx, clusters, change, r.memberLease(name))
		}); err != nil {
			return err
		}
	}
	return nil
}

// setStationAgents removes the retired namespaces (with a tree) and writes each Station DaemonSet as the run makes it.
func (r *Run) setStationAgents(ctx context.Context, _ State) error {
	for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		member := r.Site.Members[name]
		if r.Tree != nil {
			retired, err := r.retired(ctx, name)
			if err != nil {
				return fmt.Errorf("cluster %s: %w", name, err)
			}
			for _, namespace := range retired {
				if err := r.checkMemberLease(ctx, name); err != nil {
					return err
				}
				if err := member.CoreV1().Namespaces().Delete(ctx, namespace, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
					return fmt.Errorf("cluster %s: namespace %s: %w", name, namespace, err)
				}
			}
		}
		for _, daemonSet := range StationDaemonSets {
			// The DaemonSet's controller writes its status meanwhile: a write that conflicts reads it anew.
			if err := r.retryWrite(ctx, func() error {
				has, made, err := r.stationDaemonSet(ctx, name, daemonSet)
				if err != nil || has == nil {
					return err
				}
				if err := r.checkMemberLease(ctx, name); err != nil {
					return err
				}
				_, err = member.AppsV1().DaemonSets(stationNamespace).Update(ctx, made, metav1.UpdateOptions{})
				return err
			}); err != nil {
				return fmt.Errorf("cluster %s: %w", name, err)
			}
		}
	}
	return nil
}

// nodeAgentsLeft are the node agents' DaemonSets of every cluster not yet replaced and ready.
func (r *Run) nodeAgentsLeft(ctx context.Context, _ Snapshot) ([]string, error) {
	return r.daemonSetsLeft(ctx, agentNamespace, func(want ClusterState) map[string]map[string]string {
		return map[string]map[string]string{nodeAgentDaemon: {"": want.NodeAgent}}
	})
}

// stationAgentsLeft are Station's DaemonSets of every cluster not yet replaced and ready.
func (r *Run) stationAgentsLeft(ctx context.Context, _ Snapshot) ([]string, error) {
	return r.daemonSetsLeft(ctx, stationNamespace, func(want ClusterState) map[string]map[string]string {
		daemonSets := map[string]map[string]string{}
		for _, name := range StationDaemonSets {
			daemonSets[name] = map[string]string{"station-agent": want.StationAgent, "wireguard": want.StationWireguard}
		}
		return daemonSets
	})
}

// daemonSetsLeft are the DaemonSets in namespace of every cluster, as stated of it (name -> container -> image), not
// yet replaced and ready.
func (r *Run) daemonSetsLeft(ctx context.Context, namespace string, stated func(ClusterState) map[string]map[string]string) ([]string, error) {
	var left []string
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		daemonSets := stated(r.Desired.Clusters[cluster])
		for _, name := range slices.Sorted(maps.Keys(daemonSets)) {
			reading, err := daemonSetSettled(ctx, r.Site.Members[cluster], namespace, name, daemonSets[name])
			if err != nil {
				return nil, err
			}
			if reading != "" {
				left = append(left, cluster+" "+reading)
			}
		}
	}
	return left, nil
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
	agent, err := clusterAgent(ctx, member)
	if err != nil {
		return "", err
	}
	deployment, container := agent.Deployment, agent.Container
	container.Image = want.Agent
	if tools, found := clusterupgrade.FindArgument(container.Args, "--image"); found {
		tools.Set(container.Args, want.Tools)
	}
	if metrics, found := clusterupgrade.FindArgument(container.Args, "--metrics-bind-address"); found {
		metrics.Set(container.Args, agentMetricsAddress)
	} else {
		container.Args = append(container.Args, "--metrics-bind-address="+agentMetricsAddress)
	}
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

// stationDaemonSet is one of Station's DaemonSets as a cluster has it and as the run makes it; neither where the
// cluster does not run it. A run with a tree makes it what the tree's station-agent.yaml states, the whole spec but
// the selector (which a DaemonSet keeps), with the release's images: the template and the binaries it starts are one
// commit's and are written at once. A run without one (going back, or to a record) sets its images only. Either
// hands its rollout to the cluster agent (OnDelete, rlark.io/rollout).
func (r *Run) stationDaemonSet(ctx context.Context, cluster, name string) (has, made *appsv1.DaemonSet, err error) {
	has, err = r.Site.Members[cluster].AppsV1().DaemonSets(stationNamespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	want := r.Desired.Clusters[cluster]
	made = has.DeepCopy()
	if r.Tree != nil {
		stated, err := statedStationDaemonSet(r.Tree.Files["station-agent.yaml"], name, want)
		if err != nil {
			return nil, nil, err
		}
		made.Spec = stated.Spec
		made.Spec.Selector = has.Spec.Selector
	}
	for i, container := range made.Spec.Template.Spec.Containers {
		if image, ours := stationContainers[container.Name]; ours {
			made.Spec.Template.Spec.Containers[i].Image = image(want)
		}
	}
	// The cluster's account of the site's registry is the one it pulls with, and no other; none stated leaves it.
	made.Spec.Template.Spec.ImagePullSecrets = has.Spec.Template.Spec.ImagePullSecrets
	if want.StationPullSecret != "" {
		made.Spec.Template.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: want.StationPullSecret}}
	}
	made.Spec.UpdateStrategy = appsv1.DaemonSetUpdateStrategy{Type: appsv1.OnDeleteDaemonSetStrategyType}
	if _, set := made.Annotations[rolloutAnnotation]; !set {
		metav1.SetMetaDataAnnotation(&made.ObjectMeta, rolloutAnnotation, "{}")
	}
	return has, made, nil
}

// retired lists the RetiredNamespaces the cluster still has and is not removing already.
func (r *Run) retired(ctx context.Context, cluster string) ([]string, error) {
	var present []string
	for _, name := range RetiredNamespaces {
		namespace, err := r.Site.Members[cluster].CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) || err == nil && namespace.DeletionTimestamp != nil {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("cluster %s: namespace %s: %w", cluster, name, err)
		}
		present = append(present, name)
	}
	return present, nil
}

// stationDaemonSetView is what a run compares of a Station DaemonSet, as JSON has it.
func stationDaemonSetView(daemonSet *appsv1.DaemonSet) any {
	return jsonValue(map[string]any{"metadata": map[string]any{"annotations": map[string]string{rolloutAnnotation: daemonSet.Annotations[rolloutAnnotation]}}, "spec": daemonSet.Spec})
}

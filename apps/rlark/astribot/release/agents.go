package release

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	"github.com/rlinf/rlark/apps/rlark/astribot/objects"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/observe"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const stationAgentStage = "station-agents"

// stationAgentChanges are the Station agents' images and pull account, and with a tree every field of a Station
// DaemonSet that differs from what the tree states.
func (r *Run) stationAgentChanges(ctx context.Context, current State) ([]Change, error) {
	changes := stationImageChanges(current, r.Desired)
	if r.Tree == nil {
		return changes, nil
	}
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		for _, name := range StationDaemonSets {
			made, err := r.stationTemplateChanges(ctx, cluster, name)
			if err != nil {
				return nil, err
			}
			changes = append(changes, made...)
		}
	}
	return changes, nil
}

// stationImageChanges are the Station agents' images and pull account. A container the cluster's DaemonSets do not have
// is not compared: the cluster runs none of it.
func stationImageChanges(current, desired State) []Change {
	var changes []Change
	for _, name := range slices.Sorted(maps.Keys(desired.Clusters)) {
		now, want := current.Clusters[name], desired.Clusters[name]
		if now.StationAgent != "" {
			changed(stationAgentStage, name+" station-agent", now.StationAgent, want.StationAgent, &changes)
		}
		if now.StationWireguard != "" {
			changed(stationAgentStage, name+" station-wireguard", now.StationWireguard, want.StationWireguard, &changes)
		}
		if now.GatewayProgram != "" {
			changed(stationAgentStage, name+" gateway-program", now.GatewayProgram, want.GatewayProgram, &changes)
		}
		if want.StationPullSecret != "" {
			changed(stationAgentStage, name+" Station DaemonSets' pull secret", now.StationPullSecret, want.StationPullSecret, &changes)
		}
	}
	return changes
}

// stationTemplateChanges are the fields of a cluster's Station DaemonSet the run changes, but its images and pull
// account, which stationImageChanges names.
func (r *Run) stationTemplateChanges(ctx context.Context, cluster, name string) ([]Change, error) {
	has, made, err := r.stationDaemonSet(ctx, cluster, name)
	if err != nil || has == nil {
		return nil, err
	}
	// What the cluster's API server makes of it, so that what it fills in is no difference.
	served, err := r.Site.Members[cluster].AppsV1().DaemonSets(stationNamespace).Update(ctx, made, metav1.UpdateOptions{DryRun: []string{metav1.DryRunAll}})
	if err != nil {
		return nil, fmt.Errorf("cluster %s: DaemonSet %s as the tree states it: %w", cluster, name, err)
	}
	var changes []Change
	for _, difference := range declared.Differences(has.Spec, served.Spec, true) {
		if !strings.HasSuffix(difference.Path, "].image") && !strings.Contains(difference.Path, ".imagePullSecrets") {
			changes = append(changes, Change{Stage: stationAgentStage, What: cluster + " DaemonSet " + name + " spec." + difference.Path, From: difference.From, To: difference.To})
		}
	}
	return changes, nil
}

func (r *Run) nodeAgentChanges(_ context.Context, current State) ([]Change, error) {
	var changes []Change
	for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		changed("node-agents", name+" node agents", current.Clusters[name].NodeAgent, r.Desired.Clusters[name].NodeAgent, &changes)
	}
	return changes, nil
}

// setNodeAgents changes each cluster's declared node agent image, which its cluster agent rolls out.
func (r *Run) setNodeAgents(ctx context.Context, current State) error {
	clusters := r.Site.Management.Resource(objects.ClusterGVR)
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

// setStationAgents writes each Station DaemonSet as the run makes it.
func (r *Run) setStationAgents(ctx context.Context, _ State) error {
	for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		member := r.Site.Members[name]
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
func (r *Run) nodeAgentsLeft(ctx context.Context, _ observe.Snapshot) ([]string, error) {
	return r.daemonSetsLeft(ctx, agentNamespace, []string{nodeAgentDaemon}, func(want ClusterState, container corev1.Container) bool {
		return want.NodeAgent == "" || container.Image == want.NodeAgent
	})
}

// stationAgentsLeft are Station's DaemonSets of every cluster not yet replaced and ready.
func (r *Run) stationAgentsLeft(ctx context.Context, _ observe.Snapshot) ([]string, error) {
	return r.daemonSetsLeft(ctx, stationNamespace, StationDaemonSets, func(want ClusterState, container corev1.Container) bool {
		image := want.stationImage(container.Name)
		return image == nil || container.Image == *image
	})
}

// daemonSetsLeft are the DaemonSets names in namespace of every cluster not yet replaced and ready; asStated says
// whether a container of theirs runs the image stated of its cluster.
func (r *Run) daemonSetsLeft(ctx context.Context, namespace string, names []string, asStated func(ClusterState, corev1.Container) bool) ([]string, error) {
	var left []string
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		want := r.Desired.Clusters[cluster]
		for _, name := range slices.Sorted(slices.Values(names)) {
			reading, err := daemonSetSettled(ctx, r.Site.Members[cluster], namespace, name, func(container corev1.Container) bool { return asStated(want, container) })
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

// stationDaemonSet is one of Station's DaemonSets as a cluster has it and as the run makes it; neither where the
// cluster does not run it. A run with a tree writes the spec the tree states and the release's images at once, so that
// a template never starts another commit's binaries; a run without one sets the images only. The selector and the
// annotation rlark.io/rollout, both the DaemonSet's since it was made, stay.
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
		if image := want.stationImage(container.Name); image != nil {
			made.Spec.Template.Spec.Containers[i].Image = *image
		}
	}
	// The cluster's account of the site's registry is the one it pulls with, and no other; none stated leaves it.
	made.Spec.Template.Spec.ImagePullSecrets = has.Spec.Template.Spec.ImagePullSecrets
	if want.StationPullSecret != "" {
		made.Spec.Template.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: want.StationPullSecret}}
	}
	return has, made, nil
}

// statedStationDaemonSet is the DaemonSet name of the tree's astribot/station/deploy/station-agent.yaml, rendered with the
// cluster's images and the site's pull account.
func statedStationDaemonSet(file, name string, want ClusterState) (*appsv1.DaemonSet, error) {
	rendered := strings.NewReplacer("REPLACE_RLARK_IMAGE", want.StationAgent, "REPLACE_PRIVATE_WIREGUARD_IMAGE", want.StationWireguard,
		"REPLACE_IMAGE_PULL_SECRET", want.StationPullSecret).Replace(file)
	stated, err := declared.Objects("station-agent.yaml", []byte(rendered))
	if err != nil {
		return nil, err
	}
	for _, object := range stated {
		if object.GetKind() == "DaemonSet" && object.GetName() == name {
			daemonSet, err := objects.Typed[appsv1.DaemonSet](object)
			return &daemonSet, err
		}
	}
	return nil, fmt.Errorf("station-agent.yaml has no DaemonSet %s", name)
}

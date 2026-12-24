package release

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

// stationAgentChanges are the Station agents' images and pull account, and with a tree every field of a Station
// DaemonSet that differs from what the tree states.
func (r *Run) stationAgentChanges(ctx context.Context, current State) ([]Change, error) {
	const stage = "station-agents"
	changes := Changes(stage, current, r.Desired)
	if r.Tree == nil {
		return changes, nil
	}
	for _, cluster := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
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

// stationDaemonSetView is what a run compares of a Station DaemonSet, as JSON has it.
func stationDaemonSetView(daemonSet *appsv1.DaemonSet) any {
	return jsonValue(map[string]any{"metadata": map[string]any{"annotations": map[string]string{rolloutAnnotation: daemonSet.Annotations[rolloutAnnotation]}}, "spec": daemonSet.Spec})
}

// statedStationDaemonSet is the DaemonSet name of the tree's astribot/station/deploy/station-agent.yaml, rendered with the
// cluster's images and the site's pull account.
func statedStationDaemonSet(file, name string, want ClusterState) (*appsv1.DaemonSet, error) {
	rendered := strings.NewReplacer("REPLACE_RLARK_IMAGE", want.StationAgent, "REPLACE_PRIVATE_WIREGUARD_IMAGE", want.StationWireguard,
		"REPLACE_IMAGE_PULL_SECRET", want.StationPullSecret).Replace(file)
	for _, document := range bytes.Split([]byte(rendered), []byte("\n---")) {
		var daemonSet appsv1.DaemonSet
		if err := yaml.Unmarshal(document, &daemonSet); err != nil {
			return nil, fmt.Errorf("station-agent.yaml: %w", err)
		}
		if daemonSet.Kind == "DaemonSet" && daemonSet.Name == name {
			return &daemonSet, nil
		}
	}
	return nil, fmt.Errorf("station-agent.yaml has no DaemonSet %s", name)
}

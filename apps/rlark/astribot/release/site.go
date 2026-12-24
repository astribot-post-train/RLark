package release

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"
)

// The objects of a member cluster the release deploys by itself: what a
// cluster is in RLark with (rlarkadm's agent) and Station's own.
const (
	agentNamespace   = "rlark-system"
	nodeAgentDaemon  = "rlark-agent-node"
	stationNamespace = identity.StationNamespace
	// rolloutAnnotation hands a DaemonSet's rollout to the cluster agent.
	rolloutAnnotation = "rlark.io/rollout"
	// templateGenerationLabel is the label the DaemonSet controller gives each Pod, the template generation it was
	// made from (the DaemonSet's is its appsv1.DeprecatedTemplateGeneration annotation); the agent's rollout
	// (astribot/rollout) replaces Pods by the same pair.
	templateGenerationLabel = "pod-template-generation"
)

// Station's services of the control plane.
const (
	stationAPI        = "station-api"
	stationController = "station-controller"
)

// RetiredNamespaces are what a site ran by hand before Station took it over (station-forwarder, now station-gateway):
// a release with a tree removes them from every member cluster that still has them, a delisted one when it returns.
var RetiredNamespaces = []string{"rlark-station-system"}

// StationDaemonSets are Station's DaemonSets in every member cluster;
// stationContainers which image each container of them runs.
var (
	StationDaemonSets = []string{"station-agent-network", "station-agent-host"}
	stationContainers = map[string]func(ClusterState) string{
		"station-agent": func(c ClusterState) string { return c.StationAgent },
		"wireguard":     func(c ClusterState) string { return c.StationWireguard },
		// The host's gateway program, which the wireguard image carries (station-agent-host).
		"gateway-program": func(c ClusterState) string { return c.GatewayProgram },
	}
)

// ControlPlane is the management machine's containers: RLark's server,
// controller-manager, gateway and console, Station's API and controller, one
// compose service each.
type ControlPlane interface {
	// Images is service -> the image of its container, running or not, or the env file's where it has none: the state
	// recorded before a run names an image for every service, which a run back needs.
	Images(ctx context.Context) (map[string]string, error)
	// Configs is service -> the hash of the definition its running container was made from.
	Configs(ctx context.Context) (map[string]string, error)
	// Compose is the compose file and its env file but the services' images, as the machine has them.
	Compose(ctx context.Context) (*ComposeFile, error)
	// Hashes is service -> the hash of its definition by compose and images, as the machine's compose makes it.
	Hashes(ctx context.Context, compose ComposeFile, images map[string]string) (map[string]string, error)
	// Write writes compose's file and values; the services' images in the env file stay, and nothing is started.
	Write(ctx context.Context, compose ComposeFile) error
	// Set starts the service anew with image; the others are not touched.
	Set(ctx context.Context, service, image string) error
	// Pull brings an image onto the machine.
	Pull(ctx context.Context, image string) error
}

// Site is an environment as the command reaches it.
type Site struct {
	Environment Environment
	// Management is the management plane as the command's own identity in kcp; Core the same, typed, for
	// the Addon Packages (ConfigMaps) it publishes.
	Management dynamic.Interface
	Core       kubernetes.Interface
	Members    map[string]kubernetes.Interface
	// MemberDefinitions are the same clusters, by the same kubeconfigs, for
	// the definitions the release writes into each (server-side apply).
	MemberDefinitions map[string]dynamic.Interface
	// Delisted are the management plane's clusters an administrator took off the list; the release leaves them out.
	Delisted []string
	Plane    ControlPlane
	// Registry is the registry the release is kept in (environment registry.source); SiteRegistry the site's own
	// (registry.site).
	Registry, SiteRegistry *RegistryClient
	// Station is Station's API and controller on the management machine, where the installer is laid down.
	Station StationHost
}

// readCluster is the management plane's Cluster name.
func readCluster(ctx context.Context, management dynamic.Interface, name string) (rlark.Cluster, error) {
	var cluster rlark.Cluster
	object, err := management.Resource(stationidentity.RLarkClusterGVR).Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		err = runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &cluster)
	}
	return cluster, err
}

func (s *Site) addons(ctx context.Context, namespace string) (map[string]rlark.Addon, error) {
	return list[rlark.Addon](ctx, s.Management.Resource(stationidentity.RLarkAddonGVR).Namespace(namespace))
}

// Installed is every cluster of the site -> the Addons installed in it.
func (s *Site) Installed(ctx context.Context) (map[string][]string, error) {
	installed := map[string][]string{}
	for name := range s.Members {
		cluster, err := readCluster(ctx, s.Management, name)
		if err != nil {
			return nil, err
		}
		addons, err := s.addons(ctx, cluster.Spec.AgentNamespace)
		if err != nil {
			return nil, err
		}
		installed[name] = slices.Sorted(maps.Keys(addons))
	}
	return installed, nil
}

// Read is what the site runs now.
func (s *Site) Read(ctx context.Context) (State, error) {
	state := State{Clusters: map[string]ClusterState{}}
	var err error
	if state.ControlPlane, err = s.Plane.Images(ctx); err != nil {
		return State{}, err
	}
	if state.ControlPlaneConfig, err = s.Plane.Configs(ctx); err != nil {
		return State{}, err
	}
	if state.Compose, err = s.Plane.Compose(ctx); err != nil {
		return State{}, err
	}
	if state.Record, err = readRecord(ctx, s.Core); err != nil {
		return State{}, err
	}

	for name, member := range s.Members {
		agent, at, err := clusterAgent(ctx, member)
		if err != nil {
			return State{}, fmt.Errorf("cluster %s: %w", name, err)
		}
		container := agent.Spec.Template.Spec.Containers[at]
		current := ClusterState{Agent: container.Image, AgentDeployment: agent.Name, Tools: argument(container.Args, "--image"), Addons: map[string]AddonState{}}
		current.agentShape = agentShapeOf(container.Resources.Limits.Memory().String(), argument(container.Args, "--metrics-bind-address"))

		if err := readStationDaemonSets(ctx, member, &current); err != nil {
			return State{}, fmt.Errorf("cluster %s: %w", name, err)
		}
		cluster, err := readCluster(ctx, s.Management, name)
		if err != nil {
			return State{}, err
		}
		current.NodeAgent, current.clusterUID = ptr.Deref(cluster.Spec.NodeAgents, rlark.ClusterNodeAgents{}).Image, cluster.UID
		installed, err := s.addons(ctx, cluster.Spec.AgentNamespace)
		if err != nil {
			return State{}, err
		}
		for addonName, addon := range installed {
			current.Addons[addonName] = AddonState{Version: addon.Spec.Version, Values: addon.Spec.Values}
		}
		state.Clusters[name] = current
	}
	return state, nil
}

// readStationDaemonSets reads Station's DaemonSets as the cluster has them, their images and the accounts they pull
// with, each read as one only while they agree.
func readStationDaemonSets(ctx context.Context, member kubernetes.Interface, current *ClusterState) error {
	pulls := map[string]bool{}
	for _, daemonSetName := range StationDaemonSets {
		daemonSet, err := member.AppsV1().DaemonSets(stationNamespace).Get(ctx, daemonSetName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return err
		}
		for _, container := range daemonSet.Spec.Template.Spec.Containers {
			switch container.Name {
			case "station-agent":
				current.StationAgent = agreeing(current.StationAgent, container.Image)
			case "wireguard":
				current.StationWireguard = container.Image
			case "gateway-program":
				current.GatewayProgram = container.Image
			}
		}
		var names []string
		for _, pull := range daemonSet.Spec.Template.Spec.ImagePullSecrets {
			names = append(names, pull.Name)
		}
		pulls[strings.Join(names, ",")] = true
	}
	current.StationPullSecret = strings.Join(slices.Sorted(maps.Keys(pulls)), " | ")
	return nil
}

// podOwner is what a Pod is of: "<cluster> <namespace>/<owner>", the owner being its Deployment, DaemonSet or
// StatefulSet. A Deployment may make a new Pod before it takes the old one away (surges); the others do not.
type podOwner struct {
	name   string
	surges bool
}

// Pods is the owner of every Pod of the member clusters by its uid. A Job's Pods and those being deleted are not
// among them.
func (s *Site) Pods(ctx context.Context) (map[string]podOwner, error) {
	pods := map[string]podOwner{}
	for name, member := range s.Members {
		list, err := member.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("cluster %s: %w", name, err)
		}
		for _, pod := range list.Items {
			// A Job's Pod (a CronJob's through its Job) is made on the Job's own time, never by a release.
			if pod.DeletionTimestamp != nil || len(pod.OwnerReferences) > 0 && pod.OwnerReferences[0].Kind == "Job" {
				continue
			}
			pods[string(pod.UID)] = podOwner{
				name:   name + " " + pod.Namespace + "/" + ownerOf(pod),
				surges: len(pod.OwnerReferences) > 0 && pod.OwnerReferences[0].Kind == "ReplicaSet",
			}
		}
	}
	return pods, nil
}

func ownerOf(pod corev1.Pod) string {
	if len(pod.OwnerReferences) == 0 {
		return pod.Name
	}
	owner := pod.OwnerReferences[0]
	if owner.Kind == "ReplicaSet" {
		// <deployment>-<pod-template-hash>
		if at := strings.LastIndex(owner.Name, "-"); at > 0 {
			return owner.Name[:at]
		}
	}
	return owner.Name
}

func agreeing(read, image string) string {
	switch read {
	case "":
		return image
	case image:
		return read
	}
	return read + " | " + image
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

// Package release holds what a release batch is checked against: a snapshot
// of the management plane, the checks that compare two snapshots, and the
// stages of a batch with the checks each one names. The checks are the
// readings a person took at each step of a rollout; a controller that walks
// the stages calls the same ones.
package release

import (
	"context"
	"fmt"
	"slices"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/utils/ptr"
)

// ObservationFresh is how old a node's last report may be: station-agent
// reports every 30 s, so two minutes is four reports missed.
const ObservationFresh = 2 * time.Minute

var (
	clusterGVR = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "clusters"}
	nodeGVR    = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "nodes"}
	addonGVR   = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "addons"}
)

// Snapshot is everything the checks read. A site is never all green, so a
// snapshot taken before a batch is the baseline a later one is compared
// with. Objects of a cluster are keyed "<clusterID>/<name>", which for an
// enrollment is its member id. As JSON its keys are sorted, so two snapshots
// of the same state differ only in takenAt.
type Snapshot struct {
	TakenAt     time.Time   `json:"takenAt"`
	SiteNetwork SiteNetwork `json:"siteNetwork"`
	// Clusters and Nodes hold status.phase.
	Clusters     map[string]string      `json:"clusters"`
	Nodes        map[string]string      `json:"nodes"`
	Enrollments  map[string]Enrollment  `json:"enrollments"`
	Addons       map[string]Addon       `json:"addons"`
	Observations map[string]Observation `json:"observations"`
}

type SiteNetwork struct {
	Ready          bool     `json:"ready"`
	FullyConnected bool     `json:"fullyConnected"`
	Members        int32    `json:"members"`
	Unreachable    []string `json:"unreachable,omitempty"`
}

type Enrollment struct {
	Phase      string   `json:"phase"`
	ConfigHash string   `json:"configHash,omitempty"`
	Problems   []string `json:"problems,omitempty"`
	// Links is hub -> state.
	Links map[string]string `json:"links,omitempty"`
}

type Addon struct {
	Phase   string `json:"phase"`
	Version string `json:"version,omitempty"`
}

type Observation struct {
	ReportedAt time.Time `json:"reportedAt"`
	// Fresh is ReportedAt against the snapshot's own time, so that a
	// baseline says what was fresh when it was taken.
	Fresh bool `json:"fresh"`
	// GatewayLevel is the newest document the node's station-gateway
	// understands, 0 when it states none.
	GatewayLevel int32 `json:"gatewayLevel,omitempty"`
	// Pressures are the pressure conditions of the member Node: empty for a
	// Node under none, null when the report was stored without them.
	Pressures []string `json:"pressures"`
}

// Read takes a snapshot of the management plane. Nothing is read from a
// member cluster: what a cluster's agents report is already here.
func Read(ctx context.Context, client dynamic.Interface, now time.Time) (Snapshot, error) {
	snapshot := Snapshot{
		TakenAt:      now.UTC().Truncate(time.Second),
		Clusters:     map[string]string{},
		Nodes:        map[string]string{},
		Enrollments:  map[string]Enrollment{},
		Addons:       map[string]Addon{},
		Observations: map[string]Observation{},
	}

	network, err := readSiteNetwork(ctx, client)
	if err != nil {
		return Snapshot{}, err
	}
	slices.Sort(network.Status.Unreachable)
	snapshot.SiteNetwork = SiteNetwork{
		Ready:          meta.IsStatusConditionTrue(network.Status.Conditions, "Ready"),
		FullyConnected: meta.IsStatusConditionTrue(network.Status.Conditions, "FullyConnected"),
		Members:        network.Status.Members,
		Unreachable:    network.Status.Unreachable,
	}

	clusters, err := Clusters(ctx, client)
	if err != nil {
		return Snapshot{}, err
	}
	for clusterID, cluster := range clusters {
		snapshot.Clusters[clusterID] = string(cluster.Status.Phase)
		if err := snapshot.readCluster(ctx, client, clusterID, cluster.Spec.AgentNamespace); err != nil {
			return Snapshot{}, err
		}
		enrollments := client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(cluster.Spec.AgentNamespace)
		if err := snapshot.readEnrollments(ctx, enrollments, clusterID, now); err != nil {
			return Snapshot{}, err
		}
	}
	return snapshot, nil
}

// readCluster reads a cluster's nodes and Addons, which the management plane keeps in namespace.
func (snapshot *Snapshot) readCluster(ctx context.Context, client dynamic.Interface, clusterID, namespace string) error {
	nodes, err := list[rlark.Node](ctx, client.Resource(nodeGVR).Namespace(namespace))
	if err != nil {
		return err
	}
	for name, node := range nodes {
		snapshot.Nodes[clusterID+"/"+name] = string(node.Status.Phase)
	}
	addons, err := list[rlark.Addon](ctx, client.Resource(addonGVR).Namespace(namespace))
	if err != nil {
		return err
	}
	for name, addon := range addons {
		snapshot.Addons[clusterID+"/"+name] = Addon{Phase: string(addon.Status.Phase), Version: addon.Status.Version}
	}
	return nil
}

// readEnrollments reads a cluster's enrollments and the last observation of each node.
func (snapshot *Snapshot) readEnrollments(ctx context.Context, resource dynamic.ResourceInterface, clusterID string, now time.Time) error {
	enrollments, err := list[stationv1alpha1.NetworkEnrollment](ctx, resource)
	if err != nil {
		return err
	}
	for name, enrollment := range enrollments {
		status := enrollment.Status
		slices.Sort(status.Problems)
		entry := Enrollment{Phase: string(status.Phase), ConfigHash: status.ConfigHash, Problems: status.Problems}
		if len(status.Links) > 0 {
			entry.Links = map[string]string{}
		}
		for _, link := range status.Links {
			entry.Links[link.Hub] = string(link.State)
		}
		snapshot.Enrollments[clusterID+"/"+name] = entry
		if observation := status.Observation; observation != nil {
			slices.Sort(observation.Pressures)
			snapshot.Observations[clusterID+"/"+name] = Observation{
				ReportedAt: observation.ReportedAt.UTC(), Fresh: now.Sub(observation.ReportedAt.Time) <= ObservationFresh,
				GatewayLevel: ptr.Deref(observation.Gateway, stationv1alpha1.GatewayProgram{}).DocumentLevel, Pressures: observation.Pressures,
			}
		}
	}
	return nil
}

func readSiteNetwork(ctx context.Context, management dynamic.Interface) (stationv1alpha1.SiteNetwork, error) {
	return get[stationv1alpha1.SiteNetwork](ctx, management.Resource(stationidentity.SiteNetworkGVR).Namespace(stationNamespace), "default")
}

func get[T any](ctx context.Context, resource dynamic.ResourceInterface, name string) (T, error) {
	object, err := resource.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		var none T
		return none, err
	}
	return typed[T](object)
}

func list[T any](ctx context.Context, resource dynamic.ResourceInterface) (map[string]T, error) {
	objects, err := resource.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	items := make(map[string]T, len(objects.Items))
	for i := range objects.Items {
		object := &objects.Items[i]
		if items[object.GetName()], err = typed[T](object); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func typed[T any](object *unstructured.Unstructured) (T, error) {
	var item T
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, &item); err != nil {
		return item, fmt.Errorf("%s %s/%s: %w", object.GetKind(), object.GetNamespace(), object.GetName(), err)
	}
	return item, nil
}

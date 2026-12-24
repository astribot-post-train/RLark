// Package release brings a site to a release. A Run walks the stages of stages.yaml; the Site is what it reads and
// writes; each stage is done once its changes read back and its checks hold, which compare a Snapshot of the
// management plane with the one taken before the run.
package release

import (
	"context"
	"slices"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/objects"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/utils/ptr"
)

// ObservationFresh is how old a node's last report may be: station-agent
// reports every 30 s, so two minutes is four reports missed.
const ObservationFresh = 2 * time.Minute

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
	nodes, err := objects.List[rlark.Node](ctx, client.Resource(objects.NodeGVR).Namespace(namespace), metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, node := range nodes {
		snapshot.Nodes[clusterID+"/"+node.Name] = string(node.Status.Phase)
	}
	addons, err := objects.List[rlark.Addon](ctx, client.Resource(objects.AddonGVR).Namespace(namespace), metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, addon := range addons {
		snapshot.Addons[clusterID+"/"+addon.Name] = Addon{Phase: string(addon.Status.Phase), Version: addon.Status.Version}
	}
	return nil
}

// readEnrollments reads a cluster's enrollments and the last observation of each node.
func (snapshot *Snapshot) readEnrollments(ctx context.Context, resource dynamic.ResourceInterface, clusterID string, now time.Time) error {
	enrollments, err := objects.List[stationv1alpha1.NetworkEnrollment](ctx, resource, metav1.ListOptions{})
	if err != nil {
		return err
	}
	for _, enrollment := range enrollments {
		id, status := clusterID+"/"+enrollment.Name, enrollment.Status
		slices.Sort(status.Problems)
		entry := Enrollment{Phase: string(status.Phase), ConfigHash: status.ConfigHash, Problems: status.Problems}
		if len(status.Links) > 0 {
			entry.Links = map[string]string{}
		}
		for _, link := range status.Links {
			entry.Links[link.Hub] = string(link.State)
		}
		snapshot.Enrollments[id] = entry
		if observation := status.Observation; observation != nil {
			slices.Sort(observation.Pressures)
			snapshot.Observations[id] = Observation{
				ReportedAt: observation.ReportedAt.UTC(), Fresh: now.Sub(observation.ReportedAt.Time) <= ObservationFresh,
				GatewayLevel: ptr.Deref(observation.Gateway, stationv1alpha1.GatewayProgram{}).DocumentLevel, Pressures: observation.Pressures,
			}
		}
	}
	return nil
}

func readSiteNetwork(ctx context.Context, management dynamic.Interface) (stationv1alpha1.SiteNetwork, error) {
	return objects.Get[stationv1alpha1.SiteNetwork](ctx, management.Resource(stationidentity.SiteNetworkGVR).Namespace(stationNamespace), "default")
}

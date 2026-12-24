package stationapi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/keyindex"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// KubernetesObservationSink stores the latest validated report of a node in status.observation of its NetworkEnrollment,
// which the node's first report creates. The rest of the status is station-controller's.
type KubernetesObservationSink struct {
	Client dynamic.Interface
	Now    func() time.Time

	// Enrolled is the enrollment each public key is enrolled with; Admitted the admission a machine that has not
	// enrolled yet redeemed with it; Declared the node the SiteNetwork declares with it.
	Enrolled, Admitted, Declared *keyindex.Index
}

func (s *KubernetesObservationSink) Store(
	ctx context.Context, evidence stationidentity.Evidence, observation stationidentity.Observation,
) error {
	namespace, err := agentNamespace(ctx, s.Client, evidence.ClusterID)
	if err != nil {
		return fmt.Errorf("resolve observation namespace: %w", err)
	}
	members, err := s.peerMembers(ctx, observation.Wireguard)
	if err != nil {
		return err
	}
	status := observationStatus(evidence, observation, members, s.Now())
	patch, _ := json.Marshal(map[string]interface{}{"status": map[string]interface{}{"observation": status}})
	resource := s.Client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	report := func() error {
		_, err := resource.Patch(ctx, evidence.NodeName, types.MergePatchType, patch, metav1.PatchOptions{}, "status")
		return err
	}
	if err = report(); apierrors.IsNotFound(err) {
		// The node's first report: the record is of the Node that was verified.
		_, err = typedobject.Create(ctx, resource, &v1alpha1.NetworkEnrollment{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NetworkEnrollment"},
			ObjectMeta: metav1.ObjectMeta{Name: evidence.NodeName, Namespace: namespace},
			Spec: v1alpha1.NetworkEnrollmentSpec{
				ClusterID: evidence.ClusterID, NodeUID: evidence.NodeUID, SystemUUID: evidence.NodeInfo.SystemUUID,
			},
		})
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create NetworkEnrollment: %w", err)
		}
		err = report()
	}
	if err != nil {
		return fmt.Errorf("patch the observation of NetworkEnrollment: %w", err)
	}
	return nil
}

// peerMembers names the peers a node reports by public key. What is stored is the member each key is enrolled as,
// or the node a redeemed admission or the SiteNetwork gives it to before it enrolls (that a peer reports such a key
// says its tunnel has taken the new node's document); another key is not stored.
func (s *KubernetesObservationSink) peerMembers(
	ctx context.Context, wireguard *stationidentity.WireguardObservation,
) (map[string]string, error) {
	members := map[string]string{}
	if wireguard == nil || len(wireguard.Peers) == 0 {
		return members, nil
	}
	keys := make([]string, len(wireguard.Peers))
	for i, peer := range wireguard.Peers {
		keys[i] = peer.PublicKey
	}
	// Each index is asked only for the keys the ones before it do not have: one it lacks makes it list again.
	for _, source := range []struct {
		index *keyindex.Index
		read  string
	}{{s.Enrolled, "list NetworkEnrollments"}, {s.Admitted, "list NodeAdmissions"}, {s.Declared, "read the SiteNetwork"}} {
		holders, err := source.index.Lookup(ctx, keys...)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", source.read, err)
		}
		keys = slices.DeleteFunc(keys, func(key string) bool {
			holder := holders[key]
			if holder != nil {
				members[key] = holder.Member()
			}
			return holder != nil
		})
	}
	return members, nil
}

// observationPatch is v1alpha1.NodeObservation as a merge patch has to state it: the API type leaves out what is empty,
// which would keep the value of an earlier report (only the hardware is never empty: every kubelet states it). The times
// keep the fractions of a second that metav1.Time drops.
type observationPatch struct {
	ReportedAt time.Time                    `json:"reportedAt"`
	NodeUID    string                       `json:"nodeUID"`
	SystemUUID string                       `json:"systemUUID"`
	Identity   *identityPatch               `json:"identity"`
	Hardware   v1alpha1.HardwareObservation `json:"hardware"`
	BootTime   *time.Time                   `json:"bootTime"`
	Wireguard  *wireguardPatch              `json:"wireguard"`
	Probes     []v1alpha1.StationProbe      `json:"probes"`
	Gateway    *nodeapi.GatewayProgram      `json:"gateway"`
	Agent      v1alpha1.AgentProgram        `json:"agent"`
	Pressures  []string                     `json:"pressures"`
}

type identityPatch struct {
	Category   v1alpha1.MachineCategory `json:"category"`
	Model      string                   `json:"model"`
	Source     string                   `json:"source"`
	ReportedAt time.Time                `json:"reportedAt"`
}

// wireguardPatch is the reported tunnel with its peers by member name.
type wireguardPatch struct {
	stationidentity.WireguardObservation
	Peers []namedPeer `json:"peers"`
}

type namedPeer struct {
	Name string `json:"name"`
	nodeapi.WireguardTraffic
}

func observationStatus(
	evidence stationidentity.Evidence, observation stationidentity.Observation, members map[string]string, receivedAt time.Time,
) observationPatch {
	info := evidence.NodeInfo
	status := observationPatch{
		ReportedAt: receivedAt.UTC(), NodeUID: evidence.NodeUID, SystemUUID: info.SystemUUID,
		Identity: observedNodeIdentity(evidence, receivedAt),
		Hardware: v1alpha1.HardwareObservation{
			Architecture: info.Architecture, OSImage: info.OSImage, KernelVersion: info.KernelVersion,
		},
		Probes:   append([]v1alpha1.StationProbe{}, observation.Probes...),
		BootTime: observation.BootTime, Gateway: observation.Gateway, Agent: observation.Agent,
		Pressures: append([]string{}, evidence.NodePressures...),
	}
	if wireguard := observation.Wireguard; wireguard != nil {
		peers := make([]namedPeer, 0, len(wireguard.Peers))
		for _, peer := range wireguard.Peers {
			if name := members[peer.PublicKey]; name != "" {
				peers = append(peers, namedPeer{name, peer.WireguardTraffic})
			}
		}
		status.Wireguard = &wireguardPatch{*wireguard, peers}
	}
	return status
}

// observedNodeIdentity is the machine type and model the Node's labels declare; nil when they name no type.
func observedNodeIdentity(evidence stationidentity.Evidence, receivedAt time.Time) *identityPatch {
	category, model := v1alpha1.LabelledIdentity(evidence.NodeLabels)
	if category == "" {
		return nil
	}
	return &identityPatch{Category: category, Model: model, Source: "node-labels", ReportedAt: receivedAt.UTC()}
}

package stationapi

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/keyindex"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
		return err
	}
	members, err := s.peerMembers(ctx, observation.Wireguard)
	if err != nil {
		return err
	}
	records := s.Client.Resource(stationresource.NetworkEnrollmentGVR).Namespace(namespace)
	record, err := nodeRecord(ctx, records, evidence)
	if err != nil {
		return err
	}
	reported := record.DeepCopy()
	reported.Status.Observation = nodeObservation(evidence, observation, members, s.Now())
	// The difference states what the last report said and this one does not as null.
	patch, _ := client.MergeFrom(&record).Data(reported)
	_, err = records.Patch(ctx, evidence.NodeName, types.MergePatchType, patch, metav1.PatchOptions{}, "status")
	if err != nil {
		return fmt.Errorf("patch the observation of NetworkEnrollment: %w", err)
	}
	return nil
}

// nodeRecord is the NetworkEnrollment of the node's name. The node's first report makes it, of the Node that was verified.
func nodeRecord(
	ctx context.Context, records dynamic.ResourceInterface, evidence stationidentity.Evidence,
) (v1alpha1.NetworkEnrollment, error) {
	record, err := typedobject.Get[v1alpha1.NetworkEnrollment](ctx, records, evidence.NodeName)
	if apierrors.IsNotFound(err) {
		record, err = typedobject.Create(ctx, records, &v1alpha1.NetworkEnrollment{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NetworkEnrollment"},
			ObjectMeta: metav1.ObjectMeta{Name: evidence.NodeName},
			Spec: v1alpha1.NetworkEnrollmentSpec{
				ClusterID: evidence.ClusterID, NodeUID: evidence.NodeUID, SystemUUID: evidence.NodeInfo.SystemUUID,
			},
		})
	}
	if apierrors.IsAlreadyExists(err) {
		record, err = typedobject.Get[v1alpha1.NetworkEnrollment](ctx, records, evidence.NodeName)
	}
	return record, err
}

// peerMembers names the peers a node reports by public key. What is stored is the member each key is enrolled as,
// or the node a redeemed admission or the SiteNetwork gives it to before it enrolls (that a peer reports such a key
// says its tunnel has taken the new node's document); another key is not stored.
func (s *KubernetesObservationSink) peerMembers(
	ctx context.Context, wireguard *nodeapi.WireguardObservation,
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

// nodeObservation is a report as the node's record keeps it: with what was verified of the Node, and the tunnel's peers by
// member name.
func nodeObservation(
	evidence stationidentity.Evidence, observation stationidentity.Observation, members map[string]string, receivedAt time.Time,
) *v1alpha1.NodeObservation {
	info := evidence.NodeInfo
	stored := &v1alpha1.NodeObservation{
		ReportedAt: metav1.NewTime(receivedAt), NodeUID: evidence.NodeUID, SystemUUID: info.SystemUUID,
		Identity: observedNodeIdentity(evidence, receivedAt),
		Hardware: &v1alpha1.HardwareObservation{
			Architecture: info.Architecture, OSImage: info.OSImage, KernelVersion: info.KernelVersion,
		},
		BootTime: apiTime(observation.BootTime), Probes: observation.Probes, Gateway: observation.Gateway,
		Agent: observation.Agent, Pressures: evidence.NodePressures,
	}
	if wireguard := observation.Wireguard; wireguard != nil {
		stored.Wireguard = &v1alpha1.WireguardObservation{
			Interface: wireguard.Interface, PublicKey: wireguard.PublicKey, Addresses: wireguard.Addresses,
		}
		for _, peer := range wireguard.Peers {
			if name := members[peer.PublicKey]; name != "" {
				stored.Wireguard.Peers = append(stored.Wireguard.Peers, v1alpha1.WireguardPeerObservation{
					Name: name, LatestHandshake: apiTime(peer.LatestHandshake),
					ReceivedBytes: peer.ReceivedBytes, SentBytes: peer.SentBytes,
				})
			}
		}
	}
	return stored
}

func apiTime(reported *time.Time) *metav1.Time {
	if reported == nil {
		return nil
	}
	return &metav1.Time{Time: *reported}
}

// observedNodeIdentity is the machine type and model the Node's labels declare; nil when they name no type.
func observedNodeIdentity(evidence stationidentity.Evidence, receivedAt time.Time) *v1alpha1.NodeIdentityObservation {
	category, model := v1alpha1.LabelledIdentity(evidence.NodeLabels)
	if category == "" {
		return nil
	}
	return &v1alpha1.NodeIdentityObservation{
		Category: string(category), Model: model, Source: "node-labels", ReportedAt: metav1.NewTime(receivedAt),
	}
}

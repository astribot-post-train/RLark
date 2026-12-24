package stationidentity

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

// KubernetesObservationSink stores the latest validated report of a node in
// status.observation of its NetworkEnrollment, which the node's first report
// creates. It writes nothing else of the status: the rest is station-controller's.
type KubernetesObservationSink struct {
	Client     dynamic.Interface
	Namespaces ObservationNamespaceResolver
	Now        func() time.Time

	// Enrolled is the enrollment each public key is enrolled with; Admitted the admission a machine that has not
	// enrolled yet redeemed with it; Declared the node the SiteNetwork declares with it.
	Enrolled *KeyIndex
	Admitted *KeyIndex
	Declared *DeclaredKeys
}

func (s *KubernetesObservationSink) Store(ctx context.Context, evidence Evidence, observation Observation) error {
	namespace, err := s.Namespaces.ResolveObservationNamespace(ctx, evidence.ClusterID)
	if err != nil {
		return fmt.Errorf("resolve observation namespace: %w", err)
	}
	// The observation was validated at the entry (validateObservation).
	var wireguard *wireguardObservation
	if len(observation.Wireguard) > 0 {
		_ = json.Unmarshal(observation.Wireguard, &wireguard)
	}
	members, err := s.peerMembers(ctx, wireguard)
	if err != nil {
		return err
	}
	status := observationStatus(evidence, observation, wireguard, members, clock(s.Now))
	patch, _ := json.Marshal(map[string]interface{}{"status": map[string]interface{}{"observation": status}})
	resource := s.Client.Resource(NetworkEnrollmentGVR).Namespace(namespace)
	_, err = resource.Patch(ctx, evidence.NodeName, types.MergePatchType, patch, metav1.PatchOptions{}, "status")
	if apierrors.IsNotFound(err) {
		// The node's first report: the record is of the Node that was verified.
		_, err = resource.Create(ctx, untyped(&v1alpha1.NetworkEnrollment{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NetworkEnrollment"},
			ObjectMeta: metav1.ObjectMeta{Name: evidence.NodeName, Namespace: namespace},
			Spec:       v1alpha1.NetworkEnrollmentSpec{ClusterID: evidence.ClusterID, NodeUID: evidence.NodeUID, SystemUUID: evidence.SystemUUID},
		}), metav1.CreateOptions{})
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create NetworkEnrollment: %w", err)
		}
		_, err = resource.Patch(ctx, evidence.NodeName, types.MergePatchType, patch, metav1.PatchOptions{}, "status")
	}
	if err != nil {
		return fmt.Errorf("patch the observation of NetworkEnrollment: %w", err)
	}
	return nil
}

// peerMembers names the peers a node reports by public key. What is stored is the member each key is enrolled as,
// or the node a redeemed admission or the SiteNetwork gives it to before it enrolls (that a peer reports such a key
// says its tunnel has taken the new node's document); another key is not stored.
func (s *KubernetesObservationSink) peerMembers(ctx context.Context, wireguard *wireguardObservation) (map[string]string, error) {
	members := map[string]string{}
	if wireguard == nil || len(wireguard.Peers) == 0 {
		return members, nil
	}
	keys := make([]string, len(wireguard.Peers))
	for i, peer := range wireguard.Peers {
		keys[i] = peer.PublicKey
	}
	// Each index is asked only for the keys the ones before it do not have: one it lacks makes it list again.
	keys, err := nameKeys(ctx, s.Enrolled, keys, members, memberName)
	if err != nil {
		return nil, fmt.Errorf("list NetworkEnrollments: %w", err)
	}
	if keys, err = nameKeys(ctx, s.Admitted, keys, members, memberName); err != nil {
		return nil, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	if _, err = nameKeys(ctx, s.Declared, keys, members, func(name string) string { return name }); err != nil {
		return nil, fmt.Errorf("read the SiteNetwork: %w", err)
	}
	return members, nil
}

// nameKeys names in members each of keys the index has, and returns the others.
func nameKeys[V any](ctx context.Context, index *keyCache[V], keys []string, members map[string]string, name func(V) string) ([]string, error) {
	byKey, err := index.Lookup(ctx, keys...)
	if err != nil {
		return nil, err
	}
	var others []string
	for _, key := range keys {
		if holder, found := byKey[key]; found {
			members[key] = name(holder)
		} else {
			others = append(others, key)
		}
	}
	return others, nil
}

func observationStatus(evidence Evidence, observation Observation, wireguard *wireguardObservation, members map[string]string, receivedAt time.Time) map[string]interface{} {
	// A merge patch keeps what it does not name: what this report lacks is written as null.
	info := evidence.NodeInfo
	status := map[string]interface{}{
		"reportedAt": receivedAt.UTC().Format(time.RFC3339Nano),
		"nodeUID":    evidence.NodeUID,
		"systemUUID": evidence.SystemUUID,
		"bootTime":   nil,
		"wireguard":  nil,
		"probes":     append([]Probe{}, observation.Probes...),
		"gateway":    observation.Gateway,
		"agent":      observation.Agent,
		// Written as a list even when empty: that is what tells a Node under no
		// pressure from a report stored before pressures were.
		"pressures": append([]string{}, evidence.NodePressures...),
		"identity":  observedNodeIdentity(evidence, receivedAt),
		"hardware":  map[string]interface{}{"architecture": info.Architecture, "osImage": info.OSImage, "kernelVersion": info.KernelVersion},
	}
	if observation.BootTime != nil {
		status["bootTime"] = observation.BootTime.UTC().Format(time.RFC3339Nano)
	}
	if wireguard != nil {
		// The peers are stored by member name, and always written: a merge patch keeps what it does not name.
		type namedPeer struct {
			Name string `json:"name"`
			wireguardTraffic
		}
		peers := make([]namedPeer, 0, len(wireguard.Peers))
		for _, peer := range wireguard.Peers {
			if name := members[peer.PublicKey]; name != "" {
				peers = append(peers, namedPeer{name, peer.wireguardTraffic})
			}
		}
		status["wireguard"] = struct {
			wireguardObservation
			Peers []namedPeer `json:"peers"`
		}{*wireguard, peers}
	}
	return status
}

// observedNodeIdentity is the machine type and model the Node's labels declare: rlark.io/robot-model and
// rlark.io/node-category on a robot, station.rlark.io/machine-type where an admission or an administrator names the
// type. Labels that name no type are no identity.
func observedNodeIdentity(evidence Evidence, receivedAt time.Time) map[string]interface{} {
	labels := evidence.NodeLabels
	declared, robotModel, nodeCategory := strings.ToLower(labels["station.rlark.io/machine-type"]), labels["rlark.io/robot-model"], labels["rlark.io/node-category"]
	model := labels["station.rlark.io/machine-model"]
	var category v1alpha1.MachineCategory
	switch {
	case declared == "robot":
		category = v1alpha1.MachineCategoryRobot
	case declared == "server":
		category = v1alpha1.MachineCategoryServer
	case robotModel != "" || nodeCategory == "robot":
		category, model = v1alpha1.MachineCategoryRobot, cmp.Or(model, robotModel)
	case nodeCategory != "":
		category = v1alpha1.MachineCategoryServer
	default:
		return nil
	}
	return map[string]interface{}{
		"category": category, "model": model, "source": "node-labels",
		"reportedAt": receivedAt.UTC().Format(time.RFC3339Nano),
	}
}

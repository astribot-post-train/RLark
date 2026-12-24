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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

const (
	stationGroup   = "station.rlark.io"
	stationVersion = "v1alpha1"
)

// nestedString is the string at fields of object, "" when there is none.
func nestedString(object *unstructured.Unstructured, fields ...string) string {
	value, _, _ := unstructured.NestedString(object.Object, fields...)
	return value
}

// typed reads one of our own objects (or lists) into its API type. The API server has checked the object against
// the schema made from that type, so it converts.
func typed[T any](object map[string]interface{}) *T {
	var value T
	_ = runtime.DefaultUnstructuredConverter.FromUnstructured(object, &value)
	return &value
}

// untyped is a typed object as the dynamic client writes it.
func untyped(object any) *unstructured.Unstructured {
	content, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(object)
	return &unstructured.Unstructured{Object: content}
}

// timestamp is t as the API writes it, "" when there is none.
func timestamp(t *metav1.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func setAnnotation(object metav1.Object, key, value string) {
	annotations := object.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[key] = value
	object.SetAnnotations(annotations)
}

var rlarkClusterGVR = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "clusters"}

// ObservationNamespaceResolver maps a trusted RLark cluster ID to its
// management-plane agentNamespace.
type ObservationNamespaceResolver interface {
	ResolveObservationNamespace(context.Context, string) (string, error)
}

// KubernetesClusterNamespaceResolver reads the current RLark Cluster objects
// on every call; labels are not used to establish membership.
type KubernetesClusterNamespaceResolver struct{ Client dynamic.Interface }

func (r KubernetesClusterNamespaceResolver) ResolveObservationNamespace(ctx context.Context, clusterID string) (string, error) {
	clusters, err := r.Client.Resource(rlarkClusterGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("list registered RLark Clusters: %w", err)
	}
	// The namespace of the Cluster of that name, which no other Cluster may claim.
	namespace, claims := "", map[string]int{}
	for i := range clusters.Items {
		agentNamespace, _, _ := unstructured.NestedString(clusters.Items[i].Object, "spec", "agentNamespace")
		claims[agentNamespace]++
		if clusters.Items[i].GetName() == clusterID {
			namespace = agentNamespace
		}
	}
	if namespace == "" {
		return "", ErrClusterNotRegistered
	}
	if claims[namespace] > 1 {
		return "", fmt.Errorf("multiple RLark Clusters claim agent namespace %q", namespace)
	}
	return namespace, nil
}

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
		_, err = resource.Create(ctx, &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": stationGroup + "/" + stationVersion, "kind": "NetworkEnrollment",
			"metadata": map[string]interface{}{"name": evidence.NodeName, "namespace": namespace},
			"spec":     map[string]interface{}{"clusterID": evidence.ClusterID, "nodeUID": evidence.NodeUID, "systemUUID": evidence.SystemUUID},
		}}, metav1.CreateOptions{})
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
	enrolled, err := s.Enrolled.Lookup(ctx, keys...)
	if err != nil {
		return nil, fmt.Errorf("list NetworkEnrollments: %w", err)
	}
	var notEnrolled []string
	for _, key := range keys {
		if enrolled[key] != nil {
			members[key] = memberName(enrolled[key])
		} else {
			notEnrolled = append(notEnrolled, key)
		}
	}
	admitted, err := s.Admitted.Lookup(ctx, notEnrolled...)
	if err != nil {
		return nil, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	var notAdmitted []string
	for _, key := range notEnrolled {
		if admitted[key] != nil {
			members[key] = memberName(admitted[key])
		} else {
			notAdmitted = append(notAdmitted, key)
		}
	}
	declared, err := s.Declared.Lookup(ctx, notAdmitted...)
	if err != nil {
		return nil, fmt.Errorf("read the SiteNetwork: %w", err)
	}
	for _, key := range notAdmitted {
		if declared[key] != "" {
			members[key] = declared[key]
		}
	}
	return members, nil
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

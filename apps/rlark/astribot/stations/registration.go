package stations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// ClusterAgent names the agent of a cluster by its agent namespace, which must be that cluster's alone.
func ClusterAgent(ctx context.Context, registered dynamic.ResourceInterface, clusterID, namespace string) (string, error) {
	agentID, prefixed := strings.CutPrefix(namespace, apis.RLarkAgentNamespacePrefix)
	if !prefixed || len(validation.IsDNS1123Label(agentID)) > 0 {
		return "", refuse.Conflict("Cluster namespace does not identify a Kubernetes agent")
	}
	clusters, err := typedobject.List[rlarkv1alpha1.Cluster](ctx, registered, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	if !stationidentity.OwnsNamespaceAlone(clusters, clusterID, namespace) {
		return "", refuse.Conflict("Cluster namespace ownership could not be verified")
	}
	return agentID, nil
}

// ErrStationReplaced refuses a station whose record is not of the Node instance asked for.
var ErrStationReplaced = refuse.Conflict("Site node record no longer matches this node instance")

// RegisteredStation reads the enrollment, not retired, of the Node instance uid in a cluster, by its agent namespace.
func RegisteredStation(
	ctx context.Context, management dynamic.Interface, clusterID, namespace, name, uid string,
) (stationv1alpha1.NetworkEnrollment, error) {
	enrollments := management.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	record, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, enrollments, name)
	if err == nil && (record.Spec.ClusterID != clusterID || !record.Spec.IsOfNode(uid)) {
		err = ErrStationReplaced
	}
	return record, err
}

var errMemberReplaced = refuse.ConflictFor("Conflict", "Member node identity does not match the site node record")

// StationNode reads the station's Node in its cluster, which must be the instance uid.
func (read MemberReader) StationNode(ctx context.Context, agentID, name, uid string) (metav1.ObjectMeta, error) {
	node, status, err := read.NodeMetadata(ctx, agentID, name)
	switch {
	case status == http.StatusNotFound:
		return node, &refuse.Refusal{Status: status, AnswerReason: "NotFound", Message: "Node is absent from the member cluster"}
	case err != nil:
		return node, fmt.Errorf("member node is unavailable: %w", err)
	case string(node.UID) != uid:
		return node, errMemberReplaced
	}
	return node, nil
}

// RobotInstances tells whether a robot is still the instance (the Kubernetes Node's UID) it was asked something as. One
// that is not is a Conflict, as the Kubernetes API answers it.
type RobotInstances struct {
	Station    dynamic.Interface
	ReadMember MemberReader
}

// Validate checks the RLark Node, its record and its Cluster.
func (r RobotInstances) Validate(ctx context.Context, node *rlarkv1alpha1.Node, uid string) error {
	resource := rlarkv1alpha1.GroupVersion.WithResource("nodes").GroupResource()
	changed := apierrors.NewConflict(resource, node.Name, errors.New("site node no longer matches this robot instance"))
	isInstance := uid != "" && string(node.Status.KubernetesNodeUID) == uid && node.DeletionTimestamp == nil
	if !isInstance || node.Labels[stationv1alpha1.RobotModelLabel] == "" {
		return changed
	}
	enrollments := r.Station.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(node.Namespace)
	record, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, enrollments, node.Name)
	if err != nil {
		return err
	}
	phase := EnrollmentPhase(&record)
	recordsInstance := record.Spec.NodeUID == uid && record.DeletionTimestamp == nil
	if !recordsInstance || phase == "Retired" || phase == "Conflict" {
		return changed
	}
	cluster, err := typedobject.Get[rlarkv1alpha1.Cluster](ctx, r.Station.Resource(stationidentity.RLarkClusterGVR), record.Spec.ClusterID)
	if err != nil {
		return err
	}
	if cluster.DeletionTimestamp != nil || cluster.Spec.AgentNamespace != node.Namespace {
		return changed
	}
	return nil
}

// ValidateMember checks the Node of the robot's own cluster.
func (r RobotInstances) ValidateMember(ctx context.Context, namespace, name, uid string) error {
	agent, ok := strings.CutPrefix(namespace, apis.RLarkAgentNamespacePrefix)
	if !ok {
		return apierrors.NewBadRequest("invalid member node identity")
	}
	node, err := r.ReadMember.StationNode(ctx, agent, name, uid)
	if err == nil && node.DeletionTimestamp != nil {
		return errMemberReplaced
	}
	return err
}

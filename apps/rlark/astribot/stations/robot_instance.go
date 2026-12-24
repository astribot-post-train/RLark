package stations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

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
	node, status, err := r.ReadMember.NodeMetadata(ctx, agent, name)
	if status == http.StatusNotFound {
		return apierrors.NewNotFound(corev1.Resource("nodes"), name)
	}
	if err != nil {
		return fmt.Errorf("member node is unavailable: %w", err)
	}
	if string(node.UID) != uid || node.DeletionTimestamp != nil {
		return apierrors.NewConflict(corev1.Resource("nodes"), name, errors.New("member node identity does not match the site node record"))
	}
	return nil
}

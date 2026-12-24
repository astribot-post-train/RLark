package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// networkClusterRegistration is a registered cluster: the management namespace only it claims, and its instance.
type networkClusterRegistration struct {
	namespace string
	uid       string
}

func (s *Server) networkRegistrations(ctx context.Context) (map[string]networkClusterRegistration, error) {
	clusters, err := s.rlarkClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list network telemetry clusters: %w", err)
	}
	current := slices.DeleteFunc(clusters.Items, func(cluster rlarkv1alpha1.Cluster) bool { return !cluster.DeletionTimestamp.IsZero() })
	registrations := make(map[string]networkClusterRegistration, len(current))
	for _, cluster := range current {
		namespace := cluster.Spec.AgentNamespace
		_, contested := rlarkv1alpha1.ClusterOfNamespace(current, namespace)
		if !cluster.Spec.Delisted && namespace != "" && contested == nil {
			registrations[cluster.Name] = networkClusterRegistration{namespace, string(cluster.UID)}
		}
	}
	return registrations, nil
}

// verifyNetworkNodes returns the registered ones of refs, each with its cluster's registration. A missing or replaced
// instance is a permanent rejection for that reference.
func (s *Server) verifyNetworkNodes(ctx context.Context, refs map[observability.NodeRef]struct{}) (map[observability.NodeRef]networkClusterRegistration, error) {
	registrations, err := s.networkRegistrations(ctx)
	if err != nil {
		return nil, err
	}
	valid := make(map[observability.NodeRef]networkClusterRegistration, len(refs))
	client := s.rlarkClient.RlinfV1alpha1()
	for ref := range refs {
		registration, exists := registrations[ref.ClusterID]
		if !exists {
			continue
		}
		node, err := client.Nodes(registration.namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read network telemetry node: %w", err)
		}
		if string(node.UID) == ref.UID && node.DeletionTimestamp.IsZero() {
			valid[ref] = registration
		}
	}
	return valid, nil
}

// authorizeNetworkNodes is verifyNetworkNodes for a request; nil when the request has been answered.
func (s *Server) authorizeNetworkNodes(c *gin.Context, refs map[observability.NodeRef]struct{}) map[observability.NodeRef]networkClusterRegistration {
	nodes, err := s.verifyNetworkNodes(c.Request.Context(), refs)
	if err != nil {
		log.FromContext(c.Request.Context()).Error(err, "Network telemetry registration lookup failed")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "node registration unavailable"})
		return nil
	}
	return nodes
}

package gateway

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
)

// A Cluster's nodes and site records live in its agent namespace (spec.agentNamespace). The CRD requires it and
// provisioning names it after the Cluster, so each namespace belongs to exactly one Cluster.

// siteNetworks holds the one SiteNetwork (stationresource.SiteNetworkName).
func (g *Gateway) siteNetworks() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationresource.SiteNetworkGVR).Namespace(identity.StationNamespace)
}

func (g *Gateway) clusters() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationresource.RLarkClusterGVR)
}

// registeredClusters is every Cluster.
func (g *Gateway) registeredClusters(ctx context.Context) ([]rlarkv1alpha1.Cluster, error) {
	return typedobject.ListAll[rlarkv1alpha1.Cluster](ctx, g.clusters(), "Clusters")
}

// machines holds every Machine, in the namespace of the SiteNetwork.
func (g *Gateway) machines() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationresource.MachineGVR).Namespace(identity.StationNamespace)
}

// rlarkNodes, nodeOperations, nodeAdmissions and enrollments hold a cluster's, in its agent namespace; "" is every
// cluster's.
func (g *Gateway) rlarkNodes(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationresource.RLarkNodeGVR).Namespace(namespace)
}

func (g *Gateway) nodeOperations(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationresource.NodeOperationGVR).Namespace(namespace)
}

func (g *Gateway) nodeAdmissions(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationresource.NodeAdmissionGVR).Namespace(namespace)
}

func (g *Gateway) enrollments(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationresource.NetworkEnrollmentGVR).Namespace(namespace)
}

func (g *Gateway) nodeClasses() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationresource.NodeClassGVR)
}

func (g *Gateway) agentNamespace(ctx context.Context, clusterID string) (string, *refuse.Refusal) {
	cluster, err := typedobject.Get[rlarkv1alpha1.Cluster](ctx, g.clusters(), clusterID)
	return cluster.Spec.AgentNamespace, refuse.Lookup(err, "Cluster not found", refuse.ClusterRequestFailed)
}

// stationNamespace is agentNamespace for a handler: on failure it has answered.
func (g *Gateway) stationNamespace(c *gin.Context, clusterID string) (string, bool) {
	namespace, refused := g.agentNamespace(c.Request.Context(), clusterID)
	return namespace, !answerRefusal(c, refused)
}

// requiredClusterID is the request's cluster_id. Without one it has answered.
func requiredClusterID(c *gin.Context) (string, bool) {
	clusterID := c.Query("cluster_id")
	if clusterID == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "cluster_id is required")
	}
	return clusterID, clusterID != ""
}

// clusterNamespace reads the required cluster_id of the request and its Cluster's namespace. On failure it has
// answered.
func (g *Gateway) clusterNamespace(c *gin.Context) (clusterID, namespace string, ok bool) {
	if clusterID, ok = requiredClusterID(c); ok {
		namespace, ok = g.stationNamespace(c, clusterID)
	}
	return clusterID, namespace, ok
}

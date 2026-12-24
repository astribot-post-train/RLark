package gateway

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
)

// A Cluster's nodes and site records live in its agent namespace (spec.agentNamespace). The CRD requires it and
// provisioning names it after the Cluster, so each namespace belongs to exactly one Cluster.

// registeredClusters is every Cluster.
func (g *Gateway) registeredClusters(ctx context.Context) ([]rlarkv1alpha1.Cluster, error) {
	list, err := listAllStations(ctx, g.stationClient.Resource(stationidentity.RLarkClusterGVR))
	if err != nil {
		return nil, err
	}
	return typedobject.DecodeAll[rlarkv1alpha1.Cluster](list)
}

// stationNamespace is the agent namespace of the Cluster clusterID. On failure it has answered.
func (g *Gateway) stationNamespace(c *gin.Context, clusterID string) (string, error) {
	cluster, err := typedobject.Get[rlarkv1alpha1.Cluster](c.Request.Context(), g.stationClient.Resource(stationidentity.RLarkClusterGVR), clusterID)
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "Cluster not found")
		return "", err
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Cluster API request failed")
		return "", err
	}
	return cluster.Spec.AgentNamespace, nil
}

// clusterNamespace reads the required cluster_id of the request and its Cluster's namespace. On failure it has
// answered.
func (g *Gateway) clusterNamespace(c *gin.Context) (clusterID, namespace string, ok bool) {
	clusterID = c.Query("cluster_id")
	if clusterID == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "cluster_id is required")
		return "", "", false
	}
	namespace, err := g.stationNamespace(c, clusterID)
	return clusterID, namespace, err == nil
}

package gateway

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typed"
)

// A Cluster's nodes and site records live in its agent namespace (spec.agentNamespace). The CRD requires it and
// provisioning names it after the Cluster, so each namespace belongs to exactly one Cluster.

var stationClusterGVR = schema.GroupVersionResource{Group: "rlinf.io", Version: "v1alpha1", Resource: "clusters"}

// siteNetworks holds the one SiteNetwork, "default".
func (g *Gateway) siteNetworks() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(machineNamespace)
}

// siteNetwork is the SiteNetwork; a missing one is a NotFound error.
func (g *Gateway) siteNetwork(ctx context.Context) (*unstructured.Unstructured, error) {
	return g.siteNetworks().Get(ctx, "default", metav1.GetOptions{})
}

func (g *Gateway) clusters() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationClusterGVR)
}

// registeredClusters is every Cluster.
func (g *Gateway) registeredClusters(ctx context.Context) ([]rlarkv1alpha1.Cluster, error) {
	list, err := listAllPages(ctx, g.clusters())
	if err != nil {
		return nil, err
	}
	return typed.FromAll[rlarkv1alpha1.Cluster](list)
}

// machines holds every Machine, in the namespace of the SiteNetwork.
func (g *Gateway) machines() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace)
}

// rlarkNodes, nodeOperations, nodeAdmissions and enrollments hold a cluster's, in its agent namespace; "" is every
// cluster's.
func (g *Gateway) rlarkNodes(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(siteNodeGVR).Namespace(namespace)
}

func (g *Gateway) nodeOperations(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(namespace)
}

func (g *Gateway) nodeAdmissions(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace)
}

func (g *Gateway) enrollments(namespace string) dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
}

func (g *Gateway) nodeClasses() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.NodeClassGVR)
}

func (g *Gateway) agentNamespace(ctx context.Context, clusterID string) (string, *refusal) {
	cluster, err := typed.Get[rlarkv1alpha1.Cluster](ctx, g.clusters(), clusterID)
	return cluster.Spec.AgentNamespace, refuseLookup(err, "Cluster not found", "Cluster API request failed")
}

// stationNamespace is agentNamespace for a handler: on failure it has answered.
func (g *Gateway) stationNamespace(c *gin.Context, clusterID string) (string, error) {
	namespace, refused := g.agentNamespace(c.Request.Context(), clusterID)
	if refused != nil {
		respondRefusal(c, refused)
		return "", refused
	}
	return namespace, nil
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

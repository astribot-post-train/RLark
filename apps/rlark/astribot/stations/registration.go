package stations

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// ResolveStation verifies that a station is registered as the request names it, and names the agent of its cluster; or
// it answers the request, with unavailable when the clusters cannot be read.
func (r ObservationRoutes) ResolveStation(c *gin.Context, name, uid, unavailable string) (string, bool) {
	ctx := c.Request.Context()
	if len(validation.IsDNS1123Subdomain(name)) > 0 || len(validation.IsDNS1123Subdomain(c.Query("cluster_id"))) > 0 || uid == "" {
		r.RespondError(c, refuse.New(http.StatusBadRequest, refuse.InvalidQuery, "valid node name, cluster_id and node_uid are required"))
		return "", false
	}
	clusterID, namespace, ok := r.ClusterNamespace(c)
	if !ok {
		return "", false
	}
	agentID, err := r.clusterAgent(ctx, clusterID, namespace)
	if err != nil {
		r.Fail(c, unavailable, err)
		return "", false
	}
	if _, err := RegisteredStation(ctx, r.StationClient, clusterID, namespace, name, uid); err != nil {
		r.RespondFailure(c, "Could not read site node record", err)
		return "", false
	}
	return agentID, true
}

// Fail answers a request that was not done: a refusal as it says, another error, which it logs, as unavailable.
func (r ObservationRoutes) Fail(c *gin.Context, unavailable string, err error) {
	refused, ok := errors.AsType[*refuse.Refusal](err)
	if !ok {
		log.FromContext(c.Request.Context()).Error(err, unavailable, "cluster", c.Query("cluster_id"), "node", c.Param("name"))
		refused = refuse.Unavailable(unavailable)
	}
	r.RespondError(c, refused)
}

// clusterAgent names the agent of a cluster by its agent namespace, which must be that cluster's alone.
func (r ObservationRoutes) clusterAgent(ctx context.Context, clusterID, namespace string) (string, error) {
	agentID, prefixed := strings.CutPrefix(namespace, apis.RLarkAgentNamespacePrefix)
	if !prefixed || len(validation.IsDNS1123Label(agentID)) > 0 {
		return "", refuse.Conflict("Cluster namespace does not identify a Kubernetes agent")
	}
	clusters, err := typedobject.List[rlarkv1alpha1.Cluster](ctx, r.StationClient.Resource(stationidentity.RLarkClusterGVR), metav1.ListOptions{})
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

// StationNode reads the station's Node in its cluster, which must be the instance uid.
func (read MemberReader) StationNode(ctx context.Context, agentID, name, uid string) (metav1.ObjectMeta, error) {
	node, status, err := read.NodeMetadata(ctx, agentID, name)
	switch {
	case status == http.StatusNotFound:
		return node, refuse.New(status, "", "Node is absent from the member cluster")
	case err != nil:
		return node, err
	case string(node.UID) != uid:
		return node, refuse.Conflict("Member node identity does not match the site node record")
	}
	return node, nil
}

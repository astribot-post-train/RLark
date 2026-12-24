package stations

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// ResolveStation verifies that a station is registered as the request names it, and names the agent of its cluster; or
// it answers the request, with upstreamError when the clusters cannot be read.
func (r ObservationRoutes) ResolveStation(c *gin.Context, name, uid string, upstreamError func(error)) (string, bool) {
	ctx := c.Request.Context()
	if len(validation.IsDNS1123Subdomain(name)) > 0 || len(validation.IsDNS1123Subdomain(c.Query("cluster_id"))) > 0 || uid == "" {
		r.RespondError(c, http.StatusBadRequest, InvalidQuery, "valid node name, cluster_id and node_uid are required")
		return "", false
	}
	clusterID, namespace, ok := r.ClusterNamespace(c)
	if !ok {
		return "", false
	}
	agentID, err := r.clusterAgent(ctx, clusterID, namespace)
	if err != nil {
		r.Refuse(c, err, upstreamError)
		return "", false
	}
	if err := r.checkEnrollment(ctx, clusterID, namespace, name, uid); err != nil {
		r.Refuse(c, err, func(err error) { r.RespondKubeError(c, "Could not read site node record", err) })
		return "", false
	}
	return agentID, true
}

// Refuse answers a request that was not done: a refusal as it says, another error with other.
func (r ObservationRoutes) Refuse(c *gin.Context, err error, other func(error)) {
	if refused, ok := errors.AsType[*refusal](err); ok {
		r.RespondError.refusal(c, refused)
		return
	}
	other(err)
}

// clusterAgent names the agent of a cluster by its agent namespace, which must be that cluster's alone.
func (r ObservationRoutes) clusterAgent(ctx context.Context, clusterID, namespace string) (string, error) {
	agentID, prefixed := strings.CutPrefix(namespace, apis.RLarkAgentNamespacePrefix)
	if !prefixed || len(validation.IsDNS1123Label(agentID)) > 0 {
		return "", refuse(http.StatusConflict, Conflict, "Cluster namespace does not identify a Kubernetes agent")
	}
	clusters, err := typedobject.List[rlarkv1alpha1.Cluster](ctx, r.StationClient.Resource(stationidentity.RLarkClusterGVR), metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	if !OwnsNamespaceAlone(clusters, clusterID, namespace) {
		return "", refuse(http.StatusConflict, Conflict, "Cluster namespace ownership could not be verified")
	}
	return agentID, nil
}

// checkEnrollment refuses a station whose record is not of the Node instance uid.
func (r ObservationRoutes) checkEnrollment(ctx context.Context, clusterID, namespace, name, uid string) error {
	record, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, r.StationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace), name)
	if err != nil {
		return err
	}
	if !EnrollmentOf(&record, clusterID, uid) {
		return refuse(http.StatusConflict, Conflict, "Site node record no longer matches this node instance")
	}
	return nil
}

// StationNode reads the station's Node in its cluster, which must be the instance uid.
func (read MemberReader) StationNode(ctx context.Context, agentID, name, uid string) (metav1.ObjectMeta, error) {
	node, status, err := read.NodeMetadata(ctx, agentID, name)
	switch {
	case status == http.StatusNotFound:
		return node, refuse(status, NotFound, "Node is absent from the member cluster")
	case err != nil:
		return node, err
	case string(node.UID) != uid:
		return node, refuse(http.StatusConflict, Conflict, "Member node identity does not match the site node record")
	}
	return node, nil
}

// OwnsNamespaceAlone says that the Cluster clusterID has the agent namespace, and no other Cluster claims it.
func OwnsNamespaceAlone(clusters []rlarkv1alpha1.Cluster, clusterID, namespace string) bool {
	owned := false
	for _, cluster := range clusters {
		if cluster.Spec.AgentNamespace != namespace {
			continue
		}
		if cluster.Name != clusterID {
			return false
		}
		owned = true
	}
	return owned
}

// EnrollmentOf says whether the record is the enrollment, not retired, of that Node instance in that cluster.
func EnrollmentOf(record *stationv1alpha1.NetworkEnrollment, clusterID, nodeUID string) bool {
	return !record.Spec.Retired && record.Spec.ClusterID == clusterID && record.Spec.NodeUID == nodeUID
}

package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationclient"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type nodeNetworkSummaryClient interface {
	Read(context.Context, string, string) (stationidentity.NodeNetworkSummary, error)
}

func (g *Gateway) handleNodeNetwork(c *gin.Context) {
	clusterID, nodeName := c.Query("cluster_id"), c.Param("name")
	if clusterID == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "cluster_id is required")
		return
	}
	cluster, err := g.kubeClient.RlinfV1alpha1().Clusters().Get(c.Request.Context(), clusterID, metav1.GetOptions{})
	if apierrors.IsNotFound(err) || err == nil && cluster.Spec.Delisted && c.GetString(authRoleKey) != "admin" {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "cluster not found")
		return
	}
	if err != nil {
		respondKubeError(c, "cluster request failed", err)
		return
	}
	namespace := cluster.Spec.AgentNamespace
	node, err := g.kubeClient.RlinfV1alpha1().Nodes(namespace).Get(c.Request.Context(), nodeName, metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	var summary stationidentity.NodeNetworkSummary
	if node.Labels[stations.RobotHolderLabel] == stations.RobotHeldVendor && node.Status.KubernetesNodeUID == "" {
		// Its cluster has no Node of it to ask Station API about: its record is of the management Node.
		summary, err = g.heldNodeNetwork(c.Request.Context(), namespace, node)
	} else {
		summary, err = g.networkSummary.Read(c.Request.Context(), clusterID, nodeName)
	}
	if err != nil {
		if errors.Is(err, stationclient.ErrNetworkCredentialRejected) {
			respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "network summary service authentication failed")
			return
		}
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "network summary unavailable")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, summary)
}

// heldNodeNetwork is the network of a robot its vendor holds, from its record.
func (g *Gateway) heldNodeNetwork(ctx context.Context, namespace string, node *rlarkv1alpha1.Node) (stationidentity.NodeNetworkSummary, error) {
	enrollments := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace)
	enrollment, err := typedobject.Get[stationv1alpha1.NetworkEnrollment](ctx, enrollments, node.Name)
	if apierrors.IsNotFound(err) {
		return stationidentity.NodeNetworkSummary{State: "unreported"}, nil
	} else if err != nil {
		return stationidentity.NodeNetworkSummary{}, err
	}
	return stationidentity.SummaryOf(&enrollment, string(node.UID), time.Now()), nil
}

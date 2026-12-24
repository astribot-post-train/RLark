package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// observedStation verifies that a station is registered as the request names it, and names the agent of its cluster. An
// error that is no refusal is of the clusters, which could not be read.
func (g *Gateway) observedStation(ctx context.Context, clusterID, name, uid string) (agentID string, err error) {
	if len(validation.IsDNS1123Subdomain(name)) > 0 || len(validation.IsDNS1123Subdomain(clusterID)) > 0 || uid == "" {
		return "", refuse.New(http.StatusBadRequest, refuse.InvalidQuery, "valid node name, cluster_id and node_uid are required")
	}
	namespace, refused := g.agentNamespace(ctx, clusterID)
	if refused != nil {
		return "", refused
	}
	if agentID, err = stations.ClusterAgent(ctx, g.clusters(), clusterID, namespace); err != nil {
		return "", err
	}
	_, err = stations.RegisteredStation(ctx, g.stationClient, clusterID, namespace, name, uid)
	if err != nil && !errors.Is(err, stations.ErrStationReplaced) {
		return "", refuseKubeError("Could not read site node record", err)
	}
	return agentID, err
}

// handleStationImages answers GET /api/v1/station/stations/:name/running-images?cluster_id=&node_uid=: the images of the
// containers that run on the node.
func (g *Gateway) handleStationImages(c *gin.Context) {
	clusterID, name, uid := c.Query("cluster_id"), c.Param("name"), c.Query("node_uid")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var images []stations.RunningImage
	agentID, err := g.observedStation(ctx, clusterID, name, uid)
	if err == nil {
		images, err = stations.MemberReader(g.readStationMember).RunningImages(ctx, agentID, name, uid)
	}
	if refused, ok := errors.AsType[*refuse.Refusal](err); ok {
		respondRefusal(c, refused)
		return
	}
	if err != nil {
		log.FromContext(ctx).Error(err, "Cannot read station running images", "cluster", clusterID, "node", name)
		respondUnavailable(c, "Running container images are unavailable")
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": images})
}

func (g *Gateway) readStationMember(ctx context.Context, agentID, path string) (*http.Response, error) {
	answer, err := g.proxyKubeRequest(ctx, http.MethodGet, agentID, path, nil)
	// What failed, without the Gateway's internal URL: the message is shown to the viewer, in a close frame's 123 bytes.
	if failed, ok := errors.AsType[*url.Error](err); ok {
		err = failed.Err
	}
	return answer, err
}

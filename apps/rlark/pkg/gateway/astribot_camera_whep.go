package gateway

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"

	"github.com/gin-gonic/gin"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/camerarelay"
	"github.com/rlinf/rlark/apps/rlark/astribot/mediamtx"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

func whepCameraOf(c *gin.Context) camerarelay.Camera {
	return camerarelay.Camera{
		Owner:     actorOf(c) + "\x00" + cameraStreamOwner(c),
		Namespace: c.Query("namespace"), Node: c.Param("name"), View: c.Param("camera"),
	}
}

// cameraWHEPSource finds what serves the request's camera now. On failure it has answered.
func (g *Gateway) cameraWHEPSource(c *gin.Context) (source camerarelay.Source, ok bool) {
	namespace, name := c.Query("namespace"), c.Param("name")
	if !validNodeKey(namespace, name) || !stations.IsRobotCameraView(c.Param("camera")) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid node, namespace or camera view")
		return source, false
	}
	if !g.cameraRelay.Serves(name) {
		c.Status(http.StatusNotFound)
		return source, false
	}
	clusters, err := g.registeredClusters(c.Request.Context())
	if err != nil {
		respondUnavailable(c, refuse.ClusterRequestFailed)
		return source, false
	}
	if !slices.ContainsFunc(clusters, func(cluster rlarkv1alpha1.Cluster) bool { return cluster.Spec.AgentNamespace == namespace }) {
		respondError(c, http.StatusConflict, CodeInvalidRequest, "camera namespace is not a Cluster's")
		return source, false
	}
	source.Agent, source.Pod, ok = g.stationCameraRoutes().RunningRobotAddon(c)
	return source, ok
}

// openCameraWHEP answers POST /nodes/:name/cameras/:camera/whep: a WHEP session of the offer on the robot's camera.
func (g *Gateway) openCameraWHEP(c *gin.Context) {
	if g.cameraRelay == nil {
		c.Status(http.StatusNotFound)
		return
	}
	if !g.cameraRelay.Ready() {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	contentType, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type"))
	offer, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, mediamtx.SDPLimit))
	if err != nil || contentType != "application/sdp" || len(offer) == 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "a bounded SDP offer is required")
		return
	}
	source, ok := g.cameraWHEPSource(c)
	if !ok {
		return
	}
	camera := whepCameraOf(c)
	id, answer, status := g.cameraRelay.Open(c.Request.Context(), camera, source, offer)
	if status != http.StatusCreated {
		c.Status(status)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Location", c.Request.URL.Path+"/"+id+"?"+url.Values{"namespace": {camera.Namespace}}.Encode())
	c.Data(status, "application/sdp", answer)
}

// updateCameraWHEP answers PUT and DELETE /nodes/:name/cameras/:camera/whep/:session: the session's lease is renewed, or
// the session ends.
func (g *Gateway) updateCameraWHEP(c *gin.Context) {
	if g.cameraRelay == nil {
		c.Status(http.StatusNotFound)
		return
	}
	session := g.cameraRelay.SessionOf(c.Param("session"), whepCameraOf(c))
	if session == nil {
		c.Status(http.StatusNotFound)
		return
	}
	if c.Request.Method == http.MethodDelete {
		session.Close()
		c.Status(http.StatusAccepted)
		return
	}
	current := func() (camerarelay.Source, bool) { return g.cameraWHEPSource(c) }
	if status := session.Renew(c.Request.Context(), current); status != 0 {
		c.Status(status)
	}
}

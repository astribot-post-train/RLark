package gateway

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

//go:embed astribot_s1u_capabilities.json
var s1uCapabilities json.RawMessage

var s1uBodyVariants = func() map[string]bool {
	var profile struct {
		Variants []struct{ ID string }
	}
	if err := json.Unmarshal(s1uCapabilities, &profile); err != nil {
		panic(err) // A bundled capability profile is a build-time invariant.
	}
	variants := make(map[string]bool, len(profile.Variants))
	for _, variant := range profile.Variants {
		variants[variant.ID] = true
	}
	return variants
}()

func stationModelCapabilities(model string) json.RawMessage {
	if model == "s1u" {
		return s1uCapabilities
	}
	return nil
}

type bodyStateSample struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	Age        *float64  `json:"ageSeconds,omitempty"`
	SourceAt   *float64  `json:"sourceUnixSeconds,omitempty"`
	Frame      string    `json:"frame,omitempty"`
	Position   []float64 `json:"position,omitempty"`
	Velocity   []float64 `json:"velocity,omitempty"`
	Quaternion []float64 `json:"quaternion,omitempty"`
}

type stationBodySnapshot struct {
	stations.BodySnapshotSource
	Body      string            `json:"body"`
	Joints    []bodyStateSample `json:"joints"`
	Endpoints []bodyStateSample `json:"endpoints"`
}

func (g *Gateway) handleStationBodyState(c *gin.Context) {
	name, uid, clusterID := c.Param("name"), c.Query("node_uid"), c.Query("cluster_id")
	if len(validation.IsDNS1123Subdomain(name)) > 0 || len(validation.IsDNS1123Subdomain(clusterID)) > 0 || uid == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "valid node name, cluster_id and node_uid are required")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	observation := g.stationObservation()
	agentID, ok := observation.ResolveStation(c, name, uid, func(error) {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Could not verify cluster ownership")
	})
	if !ok {
		return
	}
	node, ok := observation.MemberNode(c, agentID, name, uid, func(error) {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Member node is unavailable")
	})
	if !ok {
		return
	}
	model, body := node.Labels[stations.RobotModelLabel], node.Labels["rlark.io/robot-body"]
	capabilities := stationModelCapabilities(model)
	c.Header("Cache-Control", "no-store")
	if capabilities == nil || !s1uBodyVariants[body] {
		c.JSON(http.StatusOK, gin.H{"state": "unsupported"})
		return
	}

	unavailable := func() {
		c.JSON(http.StatusOK, gin.H{"state": "unavailable", "body": body, "capabilities": capabilities})
	}
	pod, err := observation.ReadMember.InstalledRobotAddonPod(ctx, agentID, name)
	if pod == "" && err == nil {
		unavailable()
		return
	}
	var response *http.Response
	if err == nil {
		response, err = g.proxyKubeRequest(ctx, http.MethodGet, agentID, stations.RobotCameraAddress(pod, stations.BodySnapshotPath), nil)
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Body observer is unavailable")
		return
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		unavailable()
		return
	}
	var snapshot stationBodySnapshot
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, stations.BodySnapshotLimit)).Decode(&snapshot) != nil ||
		!snapshot.Is(uid) || snapshot.Body != body {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Body observer returned an unavailable or mismatched snapshot")
		return
	}
	c.JSON(http.StatusOK, gin.H{"state": "available", "body": body, "capabilities": capabilities, "snapshot": snapshot})
}

package gateway

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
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
	name, uid := c.Param("name"), c.Query("node_uid")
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
	node, err := observation.ReadMember.StationNode(ctx, agentID, name, uid)
	if err != nil {
		observation.Refuse(c, err, func(error) {
			respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Member node is unavailable")
		})
		return
	}
	model, body := node.Labels[stationv1alpha1.RobotModelLabel], node.Labels["rlark.io/robot-body"]
	capabilities := stationModelCapabilities(model)
	c.Header("Cache-Control", "no-store")
	if capabilities == nil || !s1uBodyVariants[body] {
		c.JSON(http.StatusOK, gin.H{"state": "unsupported"})
		return
	}

	snapshot, refused := g.readBodySnapshot(ctx, observation.ReadMember, agentID, name, uid, body)
	switch {
	case refused != nil:
		respondRefusal(c, refused)
	case snapshot == nil:
		c.JSON(http.StatusOK, gin.H{"state": "unavailable", "body": body, "capabilities": capabilities})
	default:
		c.JSON(http.StatusOK, gin.H{"state": "available", "body": body, "capabilities": capabilities, "snapshot": snapshot})
	}
}

// readBodySnapshot asks the robot's body observer for its state, nil when no observer runs there or it serves none.
func (g *Gateway) readBodySnapshot(
	ctx context.Context, read stations.MemberReader, agentID, name, uid, body string,
) (*stationBodySnapshot, *refuse.Refusal) {
	pod, err := read.InstalledRobotAddonPod(ctx, agentID, name)
	if err != nil {
		return nil, refuse.Unavailable("Body observer is unavailable")
	}
	if pod == "" {
		return nil, nil
	}
	response, err := g.proxyKubeRequest(ctx, http.MethodGet, agentID, stations.RobotCameraAddress(pod, stations.BodySnapshotPath), nil)
	if err != nil {
		return nil, refuse.Unavailable("Body observer is unavailable")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	var snapshot stationBodySnapshot
	answered := response.StatusCode == http.StatusOK &&
		json.NewDecoder(io.LimitReader(response.Body, stations.BodySnapshotLimit)).Decode(&snapshot) == nil
	if !answered || !snapshot.Is(uid) || snapshot.Body != body {
		return nil, refuse.Unavailable("Body observer returned an unavailable or mismatched snapshot")
	}
	return &snapshot, nil
}

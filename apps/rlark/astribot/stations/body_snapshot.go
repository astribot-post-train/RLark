package stations

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

//go:embed s1u_capabilities.json
var s1uCapabilities json.RawMessage

// BodyCapabilities is what the console may show of the bodies of a robot model, nil for a model without a profile.
func BodyCapabilities(model string) json.RawMessage {
	if model == stationv1alpha1.RobotModelS1U {
		return s1uCapabilities
	}
	return nil
}

var s1uBodies = func() map[string]bool {
	var profile struct {
		Variants []struct{ ID string }
	}
	if err := json.Unmarshal(s1uCapabilities, &profile); err != nil {
		panic(err) // A bundled capability profile is a build-time invariant.
	}
	bodies := make(map[string]bool, len(profile.Variants))
	for _, variant := range profile.Variants {
		bodies[variant.ID] = true
	}
	return bodies
}()

// ObservesBody says whether robots of the model with this body have a body observer.
func ObservesBody(model, body string) bool {
	return model == stationv1alpha1.RobotModelS1U && s1uBodies[body]
}

type bodySample struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	Age        *float64  `json:"ageSeconds,omitempty"`
	SourceAt   *float64  `json:"sourceUnixSeconds,omitempty"`
	Frame      string    `json:"frame,omitempty"`
	Position   []float64 `json:"position,omitempty"`
	Velocity   []float64 `json:"velocity,omitempty"`
	Quaternion []float64 `json:"quaternion,omitempty"`
}

// BodySnapshot is the newest state of a robot's joints and endpoints (astribot/s1u/device/body_observer.py).
type BodySnapshot struct {
	Version   int          `json:"version"`
	NodeUID   string       `json:"nodeUID"`
	Body      string       `json:"body"`
	Joints    []bodySample `json:"joints"`
	Endpoints []bodySample `json:"endpoints"`
}

const (
	BodySnapshotPath  = "/body-state"
	bodySnapshotLimit = 32 << 10
)

// ReadBodySnapshot reads what the robot Addon answers at BodySnapshotPath; ok when it is a readable snapshot of that
// Node instance.
func ReadBodySnapshot(answer io.Reader, nodeUID string) (snapshot BodySnapshot, ok bool) {
	err := json.NewDecoder(io.LimitReader(answer, bodySnapshotLimit)).Decode(&snapshot)
	return snapshot, err == nil && snapshot.Version == 1 && snapshot.NodeUID == nodeUID
}

// BodySnapshot asks the robot's body observer for its state, nil when no observer runs there or it serves none.
func (read MemberReader) BodySnapshot(ctx context.Context, agent, node, uid, body string) (*BodySnapshot, *refuse.Refusal) {
	pod, err := InstalledRobotAddonPod(ctx, read.Of(agent), node)
	if err != nil {
		return nil, refuse.Unavailable("Body observer is unavailable")
	}
	if pod == "" {
		return nil, nil
	}
	answer, err := read(ctx, agent, RobotCameraAddress(pod, BodySnapshotPath))
	if err != nil {
		return nil, refuse.Unavailable("Body observer is unavailable")
	}
	defer func() { _ = answer.Body.Close() }()
	if answer.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	snapshot, ok := ReadBodySnapshot(answer.Body, uid)
	if answer.StatusCode != http.StatusOK || !ok || snapshot.Body != body {
		return nil, refuse.Unavailable("Body observer returned an unavailable or mismatched snapshot")
	}
	return &snapshot, nil
}

package rlarkctl

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/robotbatch"
)

// errMotion: a robot is moved at once only by a person who sees it and has its emergency stop at hand. A command cannot
// show that anyone does, so none here asks for it, and api, which sends any body to any path, refuses it. robot pose
// --desired=home is not that: it leaves a desire for the robot's power service, and its question says so.
var errMotion = errors.New("moving a robot at once is not a command: " +
	"press the button in the console, next to the robot (robot stop-move stops it)")

// actionsWithoutMotion are the pose requests that read a roll call or stop a robot.
var actionsWithoutMotion = []string{"stop", "roll_call_status", "roll_call_stop"}

// withoutMotion is the body that may be sent to target: a pose request passes with an action without motion only.
func withoutMotion(method string, target *url.URL, body []byte) ([]byte, error) {
	if method == http.MethodGet || !strings.HasSuffix(path.Clean(target.Path), "/robots/pose") {
		return body, nil
	}
	var pose robotbatch.Pose
	if json.Unmarshal(body, &pose) != nil || !slices.Contains(actionsWithoutMotion, pose.Action) {
		return nil, errMotion
	}
	// What was judged is what is sent: a body may name its action twice.
	return json.Marshal(pose)
}

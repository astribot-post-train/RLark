package rlarkctl

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/robotbatch"
)

// errMotion: a robot is moved at once only by a person who sees it and has its emergency stop at hand. A command cannot
// show that anyone does, so none here asks for it. robot pose --desired=home is not that: it leaves a desire, which the
// robot's own power service follows once the robot is idle and ready, and its question says so.
var errMotion = errors.New("moving a robot at once is not a command: " +
	"press the button in the console, next to the robot (robot stop-move stops it)")

// actionsWithoutMotion are the pose requests that read a roll call or stop a robot.
var actionsWithoutMotion = []string{"stop", "roll_call_status", "roll_call_stop"}

// withoutMotion is the body that may be sent to target. Of the pose requests, which every request of the client is
// judged for, only one without motion passes.
func withoutMotion(method string, target *url.URL, body io.Reader) (io.Reader, error) {
	if method == http.MethodGet || !strings.HasSuffix(path.Clean(target.Path), "/robots/pose") {
		return body, nil
	}
	if body == nil {
		return nil, errMotion
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	var pose robotbatch.Pose
	if json.Unmarshal(data, &pose) != nil || !slices.Contains(actionsWithoutMotion, pose.Action) {
		return nil, errMotion
	}
	// What was judged is what is sent: a body may name its action twice.
	data, err = json.Marshal(pose)
	return bytes.NewReader(data), err
}

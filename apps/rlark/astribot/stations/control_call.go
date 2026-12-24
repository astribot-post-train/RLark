package stations

import (
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// RobotCallAnnotation marks a robot as manually called ("true").
const RobotCallAnnotation = "rlark.io/robot-call"

// RobotCallMuteLabel is the desired call voice state on a robot Node: "true" means all calls (manual and repair)
// light the red lamp without voice; unset means calls play voice. Synced downward by cluster-agent as rlark.io/robot-*.
const RobotCallMuteLabel = "rlark.io/robot-call-mute"

// RobotPoseLabel is the desired pose on a robot Node: "home.<unix seconds>" means continuously reconcile the robot to
// HOME when idle and ready; unset means any pose is allowed. Each press is a new value: a robot that left its desired
// home (taken over by external control or a Run) takes it up again only for a value set after. Synced downward by
// cluster-agent as rlark.io/robot-*.
const RobotPoseLabel = "rlark.io/robot-pose"

// robotSetting is a desired state on a robot's Node: its label or annotation key, and its name in the audit log.
type robotSetting struct {
	key     string
	isLabel bool
	audit   string
}

var (
	robotCall     = robotSetting{key: RobotCallAnnotation, audit: "robot call"}
	robotCallMute = robotSetting{key: RobotCallMuteLabel, isLabel: true, audit: "robot call mute"}
	robotPose     = robotSetting{key: RobotPoseLabel, isLabel: true, audit: "robot pose"}
)

// trueOrNone is an on/off setting on the Node: "true", or none when off.
var trueOrNone = map[bool]string{true: "true"}

func (setting robotSetting) of(node *rlarkv1alpha1.Node) string {
	if setting.isLabel {
		return node.Labels[setting.key]
	}
	return node.Annotations[setting.key]
}

// metadata is the patch that sets the setting to want ("" takes it away), with the record of it in <key>-set.
func (setting robotSetting) metadata(want, record string) map[string]any {
	var value any
	if want != "" {
		value = want
	}
	annotations := map[string]any{setting.key + "-set": record}
	if setting.isLabel {
		return map[string]any{"labels": map[string]any{setting.key: value}, "annotations": annotations}
	}
	annotations[setting.key] = value
	return map[string]any{"annotations": annotations}
}

func (r ControlRoutes) setCall(c *gin.Context) {
	var request struct {
		Active *bool `json:"active"`
	}
	if c.ShouldBindJSON(&request) != nil || request.Active == nil {
		r.fail(c, refuse.New(http.StatusBadRequest, refuse.InvalidBody, "active must be true or false"))
		return
	}
	r.setRobotNode(c, robotCall, trueOrNone[*request.Active], nil)
}

func (r ControlRoutes) setCallMute(c *gin.Context) {
	var request struct {
		Muted *bool `json:"muted"`
	}
	if c.ShouldBindJSON(&request) != nil || request.Muted == nil {
		r.fail(c, refuse.New(http.StatusBadRequest, refuse.InvalidBody, "muted must be true or false"))
		return
	}
	r.setRobotNode(c, robotCallMute, trueOrNone[*request.Muted], nil)
}

func (r ControlRoutes) setPose(c *gin.Context) {
	var request struct {
		Desired *string `json:"desired"`
	}
	valid := c.ShouldBindJSON(&request) == nil && request.Desired != nil && (*request.Desired == "" || *request.Desired == "home")
	if !valid {
		r.fail(c, refuse.New(http.StatusBadRequest, refuse.InvalidBody, "desired must be \"home\" or \"\""))
		return
	}
	if *request.Desired == "" {
		r.setRobotNode(c, robotPose, "", nil)
		return
	}
	// A home desire moves the robot later, whenever it is idle: only a robot RLark drives may carry it.
	r.setRobotNode(c, robotPose, fmt.Sprintf("home.%d", time.Now().Unix()), undriven)
}

// setRobotNode sets a robot's setting to want. It judges and writes the same version of the Node, once more on a
// conflict; judge, when set, may refuse the write. The request goes in the audit log with its actor.
func (r ControlRoutes) setRobotNode(c *gin.Context, setting robotSetting, want string, judge func(*rlarkv1alpha1.Node) *refuse.Refusal) {
	if !r.AuthorizeNode(c, c.Query("namespace"), c.Param("name")) {
		return
	}
	actor := r.Actor(c)
	r.writeNode(c, setting.audit, func(existing *rlarkv1alpha1.Node) (nodeWrite, *refuse.Refusal) {
		if refused := notRobot(existing); refused != nil {
			return nodeWrite{}, refused
		}
		if setting.of(existing) == want {
			return nodeWrite{reply: existing}, nil
		}
		if judge != nil {
			if refused := judge(existing); refused != nil {
				return nodeWrite{}, refused
			}
		}
		record := stationv1alpha1.NewRobotDesiredRecord(want, actor, time.Now())
		return nodeWrite{metadata: setting.metadata(want, record), audit: []any{"desired", want}}, nil
	})
}

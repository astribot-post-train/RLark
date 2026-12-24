package stations

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/robotbatch"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

const (
	// homeTimeout is the permit's life: the start of a press held up longer is not sent. The robot refuses for 5 s after
	// a stop, so no press made before the stop starts a movement after it.
	homeTimeout = 3 * time.Second

	stopTimeout        = 5 * time.Second
	stopAttempts       = 3
	stopAttemptTimeout = 1500 * time.Millisecond
	stopRetryAfter     = 250 * time.Millisecond
)

// poseAction is what the pose route is asked for. The actions of a roll call go on to the robot's power service by the
// same names; rollCallCheck is the Gateway's own, before a start.
type poseAction string

const (
	poseHome       poseAction = "home"
	poseStop       poseAction = "stop"
	rollCallStart  poseAction = "roll_call"
	rollCallStop   poseAction = "roll_call_stop"
	rollCallStatus poseAction = "roll_call_status"
	rollCallCheck  poseAction = "roll_call_check"
)

// pose answers POST /api/v1/rlinf.io/v1alpha1/robots/pose: home (初始姿势) in one press and its stop, commands and no
// desired state. Each reaches the robot's power service on the robot's Unix socket through the server and that node's
// own Agent. Every robot is in the audit log with the actor.
func (r RobotRoutes) pose(c *gin.Context) {
	var request robotbatch.Pose
	if err := c.ShouldBindJSON(&request); err != nil {
		r.RespondError(c, refuse.Malformed("a supported pose action and a list of robots are required"))
		return
	}
	caller, ok := r.caller(c)
	if !ok {
		return
	}
	switch action := poseAction(request.Action); action {
	case poseHome:
		r.pressPose(c, caller, action, request.Robots, r.home)
	case poseStop:
		r.pressPose(c, caller, action, request.Robots, r.stop)
	case rollCallStart, rollCallStop, rollCallStatus:
		r.rollCall(c, caller, action, request.RequestID, request.Robots)
	}
}

func (r RobotRoutes) pressPose(c *gin.Context, caller robotCaller, action poseAction, robots []robotRef,
	press func(context.Context, robotCaller, robotRef) robotOutcome) {
	ctx := c.Request.Context()
	c.JSON(http.StatusOK, batch(robots, func(robot robotRef) robotOutcome {
		outcome := press(ctx, caller, robot)
		log.FromContext(ctx).WithName("audit").Info("robot pose", "action", action, "actor", caller.actor,
			"namespace", robot.Namespace, "node", robot.Name, "status", outcome.Status, "reason", outcome.Reason)
		return outcome
	}))
}

// home has the robot permit a movement and then starts it on the permit. It ends with the caller's request: what was
// not sent to the robot yet when the caller went away is not sent any more.
func (r RobotRoutes) home(ctx context.Context, caller robotCaller, robot robotRef) robotOutcome {
	ctx, cancel := context.WithTimeout(ctx, homeTimeout)
	defer cancel()
	if refused := r.homeRefused(ctx, caller, robot); refused != nil {
		return refusedOutcome(refused)
	}
	answer, started := startPermitted(ctx, func(permit json.RawMessage) poseAnswer {
		if permit == nil {
			return r.askPose(ctx, caller, robot, map[string]any{"action": "check"})
		}
		return r.askPose(ctx, caller, robot, map[string]any{"action": "start", "before": permit})
	})
	switch {
	case answer.status == http.StatusConflict, started && answer.status == http.StatusAccepted:
		return robotOutcome{answer.status, answer.Reason}
	case started:
		return robotOutcome{http.StatusGatewayTimeout, "unknown: " + answer.failure}
	}
	return robotOutcome{http.StatusBadGateway, "not_started: " + answer.failure}
}

// startPermitted asks the robot for a permit (ask without one) and starts the movement on it. Without a permit in time
// it answers what the robot said to the check. A movement that started is one the robot was told to start: it may have
// taken that although its answer did not come back.
func startPermitted(ctx context.Context, ask func(permit json.RawMessage) poseAnswer) (answer poseAnswer, started bool) {
	check := ask(nil)
	permitted := check.status == http.StatusOK && check.Phase == "" && len(check.Before) > 0
	if !permitted || ctx.Err() != nil {
		return check, false
	}
	return ask(check.Before), true
}

// homeRefused says why the robot may not be sent home, by its Node alone.
func (r RobotRoutes) homeRefused(ctx context.Context, caller robotCaller, robot robotRef) *refuse.Refusal {
	node, refused := r.robotNode(ctx, caller, robot)
	switch {
	case refused == nil:
		return undriven(node)
	case refused.Status == http.StatusNotFound:
		return refused
	}
	// Not the management API's own status: its 504 would say that the robot may move.
	return refuse.Unavailable("not_started: " + refused.Message)
}

// stop tells the robot until it says it took it. It reads no Node for a caller whom every robot is open to, so that it
// goes out while the management plane is slow, and asks nothing about who holds the robot.
func (r RobotRoutes) stop(ctx context.Context, caller robotCaller, robot robotRef) robotOutcome {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if caller.allows != nil {
		if _, refused := r.robotNode(ctx, caller, robot); refused != nil {
			return refusedOutcome(refused)
		}
	}
	var stopped poseAnswer
	for attempt := range stopAttempts {
		if attempt > 0 {
			time.Sleep(stopRetryAfter)
		}
		attemptCtx, done := context.WithTimeout(ctx, stopAttemptTimeout)
		stopped = r.askPose(attemptCtx, caller, robot, map[string]any{"action": "stop"})
		done()
		if stopped.status == http.StatusOK {
			return robotOutcome{Status: http.StatusOK}
		}
	}
	return robotOutcome{http.StatusBadGateway, "unconfirmed: " + stopped.failure}
}

// poseAnswer is the power service's answer: its HTTP status (0: none came), a check's permit and a refusal's reason;
// failure is the status and text, or the error, for people.
type poseAnswer struct {
	status    int
	failure   string
	Before    json.RawMessage `json:"before"`
	Reason    string          `json:"reason"`
	RequestID string          `json:"request_id"`
	Phase     string          `json:"phase"`
}

func (r RobotRoutes) askPose(ctx context.Context, caller robotCaller, robot robotRef, request any) (answer poseAnswer) {
	body, _ := json.Marshal(request)
	response, err := r.ForwardPose(ctx, strings.TrimPrefix(robot.Namespace, apis.RLarkAgentNamespacePrefix), robot.Name, caller.actor, body)
	if err != nil {
		answer.failure = err.Error()
		return answer
	}
	defer response.Body.Close()
	text, err := io.ReadAll(response.Body)
	if err != nil || len(text) > 0 && json.Unmarshal(text, &answer) != nil {
		answer.failure = fmt.Sprintf("HTTP %d, unreadable: %s", response.StatusCode, bytes.TrimSpace(text))
		return answer
	}
	answer.status, answer.failure = response.StatusCode, fmt.Sprintf("HTTP %d %s", response.StatusCode, bytes.TrimSpace(text))
	return answer
}

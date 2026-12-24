package stations

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type rollCallResult struct {
	robotResult
	RequestID string `json:"request_id,omitempty"`
	Phase     string `json:"phase,omitempty"`
}

// rollCallRequest is what the robot's power service is asked. RobotID is what its speaker says, Before the permit a
// check gave.
type rollCallRequest struct {
	Action    poseAction      `json:"action"`
	RequestID string          `json:"request_id"`
	NodeUID   string          `json:"node_uid"`
	RobotID   string          `json:"robot_id,omitempty"`
	Before    json.RawMessage `json:"before,omitempty"`
}

func isUUIDv4(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.Version() == 4 && parsed.Variant() == uuid.RFC4122 && parsed.String() == id
}

func (r RobotRoutes) rollCall(c *gin.Context, caller robotCaller, action poseAction, id string, robots []robotRef) {
	onlyReads := action == rollCallStatus
	identified := isUUIDv4(id) || onlyReads && id == ""
	if len(robots) != 1 || robots[0].NodeUID == "" || !identified {
		r.RespondError(c, refuse.Malformed("roll call requires one robot with its site node_uid and a UUID v4 request_id (optional for status)"))
		return
	}
	robot, ctx := robots[0], c.Request.Context()
	if action == rollCallStop { // it reaches the robot even if the caller goes away
		ctx = context.WithoutCancel(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	answer := r.runRollCall(ctx, caller, robot, rollCallRequest{Action: action, RequestID: id, NodeUID: robot.NodeUID})
	if !onlyReads {
		log.FromContext(ctx).WithName("audit").Info("robot roll call", "action", action, "actor", caller.actor,
			"namespace", robot.Namespace, "node", robot.Name, "nodeUID", robot.NodeUID, "requestID", id,
			"status", answer.status, "reason", answer.Reason)
	}
	c.JSON(http.StatusOK, []rollCallResult{{
		robotResult: robotResult{Ref: robot, Status: answer.status, Reason: answer.Reason},
		RequestID:   answer.RequestID,
		Phase:       answer.Phase,
	}})
}

func (r RobotRoutes) runRollCall(ctx context.Context, caller robotCaller, robot robotRef, request rollCallRequest) poseAnswer {
	node, refused := r.robotNode(ctx, caller, robot)
	if refused != nil {
		return refusedAnswer(refused)
	}
	if err := r.ValidateRobot(ctx, node, robot.NodeUID); err != nil {
		return refusedAnswer(kubeFailure(err))
	}
	if request.Action == rollCallStart {
		return r.startRollCall(ctx, caller, robot, node, request)
	}
	return rollCallAnswer(r.askRollCall(ctx, caller, robot, request), http.StatusBadGateway, "unconfirmed")
}

// startRollCall has the robot permit the roll call and then starts it on the permit.
func (r RobotRoutes) startRollCall(
	ctx context.Context, caller robotCaller, robot robotRef, node *rlarkv1alpha1.Node, request rollCallRequest,
) poseAnswer {
	if refused := undriven(node); refused != nil {
		return refusedAnswer(refused)
	}
	// Use the registered robot number. A caller cannot choose text for the speaker.
	if request.RobotID = node.Labels[RobotIDLabel]; request.RobotID == "" {
		return refusedAnswer(refuse.Conflict("missing_robot_id"))
	}
	answer, started := startPermitted(ctx, func(permit json.RawMessage) poseAnswer {
		asked := request
		if asked.Before = permit; permit == nil {
			asked.Action = rollCallCheck
		}
		return r.askRollCall(ctx, caller, robot, asked)
	})
	switch {
	case started:
		return rollCallAnswer(answer, http.StatusGatewayTimeout, "unknown")
	case answer.status == http.StatusOK && answer.Phase == "": // no permit, or one too late
		return poseAnswer{status: http.StatusBadGateway, Reason: "not_started"}
	}
	return rollCallAnswer(answer, http.StatusBadGateway, "not_started")
}

func (r RobotRoutes) askRollCall(ctx context.Context, caller robotCaller, robot robotRef, request rollCallRequest) poseAnswer {
	if err := r.ValidateMemberRobot(ctx, robot.Namespace, robot.Name, robot.NodeUID); err != nil {
		return refusedAnswer(kubeFailure(err))
	}
	return r.askPose(ctx, caller, robot, request)
}

// refusedAnswer is the refusal in the form of the robot's own.
func refusedAnswer(refused *refuse.Refusal) poseAnswer {
	return poseAnswer{status: refused.Status, Reason: refused.Message}
}

func rollCallAnswer(answer poseAnswer, upstreamStatus int, upstreamReason string) poseAnswer {
	if answer.status == 0 || (answer.status >= 500 && answer.Reason == "") {
		return poseAnswer{status: upstreamStatus, Reason: upstreamReason}
	}
	return answer
}

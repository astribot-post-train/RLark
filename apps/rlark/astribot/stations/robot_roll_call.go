package stations

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type rollCallResult struct {
	robotResult
	RequestID string `json:"request_id,omitempty"`
	Phase     string `json:"phase,omitempty"`
}

// rollCallRequest is what the robot's power service is asked. RobotID is what its speaker says, Before the permit a
// roll_call_check gave.
type rollCallRequest struct {
	Action    string          `json:"action"`
	RequestID string          `json:"request_id"`
	NodeUID   string          `json:"node_uid"`
	RobotID   string          `json:"robot_id,omitempty"`
	Before    json.RawMessage `json:"before,omitempty"`
}

func isUUIDv4(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.Version() == 4 && parsed.Variant() == uuid.RFC4122 && parsed.String() == id
}

func (r RobotRoutes) rollCall(c *gin.Context, action, id string, robots []robotRef, allows func(metav1.Object) bool) {
	onlyReads := action == "roll_call_status"
	identified := isUUIDv4(id) || onlyReads && id == ""
	if len(robots) != 1 || robots[0].NodeUID == "" || !identified {
		r.RespondError(c, http.StatusBadRequest, InvalidBody,
			"roll call requires one robot with its site node_uid and a UUID v4 request_id (optional for status)")
		return
	}
	robot, actor := robots[0], r.Actor(c)
	ctx := c.Request.Context()
	if action == "roll_call_stop" {
		ctx = context.WithoutCancel(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	answer := r.runRollCall(ctx, action, id, robot, allows, actor)
	if !onlyReads {
		log.FromContext(ctx).WithName("audit").Info("robot roll call", "action", action, "actor", actor,
			"namespace", robot.Namespace, "node", robot.Name, "nodeUID", robot.NodeUID, "requestID", id,
			"status", answer.status, "reason", answer.Reason)
	}
	c.JSON(http.StatusOK, []rollCallResult{{
		robotResult: robotResult{Ref: robot, Status: answer.status, Reason: answer.Reason},
		RequestID:   answer.RequestID,
		Phase:       answer.Phase,
	}})
}

func (r RobotRoutes) runRollCall(ctx context.Context, action, id string, robot robotRef, allows func(metav1.Object) bool, actor string) poseAnswer {
	node, refused := r.robotNode(ctx, robot, allows)
	if refused != nil {
		return refused.answer()
	}
	if err := r.ValidateRobot(ctx, node, robot.NodeUID); err != nil {
		return kubeFailure(err).answer()
	}
	request := rollCallRequest{Action: action, RequestID: id, NodeUID: robot.NodeUID}
	if action == "roll_call" {
		return r.startRollCall(ctx, node, robot, actor, request)
	}
	return rollCallAnswer(r.askRollCall(ctx, robot, actor, request), http.StatusBadGateway, "unconfirmed")
}

// startRollCall has the robot permit the roll call and then starts it on the permit.
func (r RobotRoutes) startRollCall(ctx context.Context, node *rlarkv1alpha1.Node, robot robotRef, actor string, request rollCallRequest) poseAnswer {
	if refused := undriven(node); refused != nil {
		return refused.answer()
	}
	// Use the registered robot number. A caller cannot choose text for the speaker.
	if request.RobotID = node.Labels[RobotIDLabel]; request.RobotID == "" {
		return refuse(http.StatusConflict, Conflict, "missing_robot_id").answer()
	}
	check := request
	check.Action = "roll_call_check"
	permit := r.askRollCall(ctx, robot, actor, check)
	if permit.status != http.StatusOK || permit.Phase != "" {
		return rollCallAnswer(permit, http.StatusBadGateway, "not_started")
	}
	if len(permit.Before) == 0 || ctx.Err() != nil {
		return poseAnswer{status: http.StatusBadGateway, Reason: "not_started"}
	}
	request.Before = permit.Before
	return rollCallAnswer(r.askRollCall(ctx, robot, actor, request), http.StatusGatewayTimeout, "unknown")
}

func (r RobotRoutes) askRollCall(ctx context.Context, robot robotRef, actor string, request rollCallRequest) poseAnswer {
	if err := r.ValidateMemberRobot(ctx, robot.Namespace, robot.Name, robot.NodeUID); err != nil {
		return kubeFailure(err).answer()
	}
	return r.askPose(ctx, robot, actor, request)
}

// answer is the refusal in the form of the robot's own.
func (refused *refusal) answer() poseAnswer {
	return poseAnswer{status: refused.status, Reason: refused.message}
}

func rollCallAnswer(answer poseAnswer, upstreamStatus int, upstreamReason string) poseAnswer {
	if answer.status == 0 || (answer.status >= 500 && answer.Reason == "") {
		return poseAnswer{status: upstreamStatus, Reason: upstreamReason}
	}
	return answer
}

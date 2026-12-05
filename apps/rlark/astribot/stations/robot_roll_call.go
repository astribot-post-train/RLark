package stations

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type rollCallResult struct {
	robotResult
	RequestID string `json:"request_id,omitempty"`
	Phase     string `json:"phase,omitempty"`
}

func (r ControlRoutes) rollCall(c *gin.Context, action, id string, robots []robotRef, allows func(metav1.Object) bool) {
	parsed, err := uuid.Parse(id)
	validID := err == nil && parsed.Version() == 4 && parsed.Variant() == uuid.RFC4122 && parsed.String() == id
	validRequest := validID || action == "roll_call_status" && id == ""
	if len(robots) != 1 || robots[0].NodeUID == "" || !validRequest {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "roll call requires one robot with its site node_uid and a UUID v4 request_id (optional for status)")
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
	if action != "roll_call_status" {
		log.FromContext(ctx).WithName("audit").Info("robot roll call", "action", action, "actor", actor,
			"namespace", robot.Namespace, "node", robot.Name, "nodeUID", robot.NodeUID, "requestID", id,
			"status", answer.status, "reason", answer.Reason)
	}
	c.JSON(http.StatusOK, []rollCallResult{{
		robotResult: robotResult{robot, answer.status, answer.Reason},
		RequestID:   answer.RequestID,
		Phase:       answer.Phase,
	}})
}

func (r ControlRoutes) runRollCall(ctx context.Context, action, id string, robot robotRef, allows func(metav1.Object) bool, actor string) poseAnswer {
	node, status, reason := r.robotNode(ctx, robot, allows)
	if reason != "" {
		return poseAnswer{status: status, Reason: reason}
	}
	if r.ValidateRobot == nil || r.ValidateMemberRobot == nil {
		return poseAnswer{status: http.StatusServiceUnavailable, Reason: "robot_identity_unavailable"}
	}
	if err := r.ValidateRobot(ctx, node, robot.NodeUID); err != nil {
		status, reason := kubeFailure(err)
		return poseAnswer{status: status, Reason: reason}
	}
	request := map[string]any{"action": action, "request_id": id, "node_uid": robot.NodeUID}
	if action == "roll_call" {
		if node.Labels[RobotHolderLabel] != RobotHeldRLark {
			return poseAnswer{status: http.StatusConflict, Reason: "held_by_vendor"}
		}
		if _, found := node.Labels[RobotPowerStateLabel]; !found {
			return poseAnswer{status: http.StatusConflict, Reason: "no_power_service"}
		}
		// Use the registered robot number. A caller cannot choose text for the speaker.
		number := node.Labels["rlark.io/robot-id"]
		if number == "" {
			return poseAnswer{status: http.StatusConflict, Reason: "missing_robot_id"}
		}
		request["robot_id"] = number
		request["action"] = "roll_call_check"
		check := r.askRollCall(ctx, robot, actor, request)
		if check.status == http.StatusBadRequest && check.Reason == "" {
			return poseAnswer{status: http.StatusConflict, Reason: "roll_call_unavailable"}
		}
		if check.status != http.StatusOK || check.Phase != "" {
			return rollCallAnswer(check, http.StatusBadGateway, "not_started")
		}
		if len(check.Before) == 0 || ctx.Err() != nil {
			return poseAnswer{status: http.StatusBadGateway, Reason: "not_started"}
		}
		request["action"], request["before"] = action, check.Before
	}
	answer := r.askRollCall(ctx, robot, actor, request)
	if action == "roll_call" {
		return rollCallAnswer(answer, http.StatusGatewayTimeout, "unknown")
	}
	return rollCallAnswer(answer, http.StatusBadGateway, "unconfirmed")
}

func (r ControlRoutes) askRollCall(ctx context.Context, robot robotRef, actor string, request map[string]any) poseAnswer {
	if err := r.ValidateMemberRobot(ctx, robot.Namespace, robot.Name, robot.NodeUID); err != nil {
		status, reason := kubeFailure(err)
		return poseAnswer{status: status, Reason: reason}
	}
	return r.askPose(ctx, robot, actor, request)
}

func rollCallAnswer(answer poseAnswer, upstreamStatus int, upstreamReason string) poseAnswer {
	if answer.status == 0 || (answer.status >= 500 && answer.Reason == "") {
		return poseAnswer{status: upstreamStatus, Reason: upstreamReason}
	}
	return answer
}

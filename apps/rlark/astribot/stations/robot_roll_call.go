package stations

import (
	"context"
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

func isUUIDv4(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.Version() == 4 && parsed.Variant() == uuid.RFC4122 && parsed.String() == id
}

func (r ControlRoutes) rollCall(c *gin.Context, action, id string, robots []robotRef, allows func(metav1.Object) bool) {
	identified := isUUIDv4(id) || action == "roll_call_status" && id == ""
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
	if err := r.ValidateRobot(ctx, node, robot.NodeUID); err != nil {
		status, reason := kubeFailure(err)
		return poseAnswer{status: status, Reason: reason}
	}
	request := map[string]any{"action": action, "request_id": id, "node_uid": robot.NodeUID}
	if action == "roll_call" {
		return r.startRollCall(ctx, node, robot, actor, request)
	}
	return rollCallAnswer(r.askRollCall(ctx, robot, actor, request), http.StatusBadGateway, "unconfirmed")
}

// startRollCall has the robot permit the roll call and then starts it on the permit.
func (r ControlRoutes) startRollCall(ctx context.Context, node *rlarkv1alpha1.Node, robot robotRef, actor string, request map[string]any) poseAnswer {
	if status, reason := undriven(node); reason != "" {
		return poseAnswer{status: status, Reason: reason}
	}
	// Use the registered robot number. A caller cannot choose text for the speaker.
	number := node.Labels[RobotIDLabel]
	if number == "" {
		return poseAnswer{status: http.StatusConflict, Reason: "missing_robot_id"}
	}
	request["robot_id"], request["action"] = number, "roll_call_check"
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
	request["action"], request["before"] = "roll_call", check.Before
	return rollCallAnswer(r.askRollCall(ctx, robot, actor, request), http.StatusGatewayTimeout, "unknown")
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

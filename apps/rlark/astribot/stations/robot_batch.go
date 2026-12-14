package stations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// RobotPowerStateLabel is what a robot's power service says the robot is; a Node with it runs the service.
const RobotPowerStateLabel = "rlark.io/power-state"

const (
	// RobotPowerLabel is, on a robot's management Node, the power an
	// administrator wants it to have: off, powered or ready, and when that
	// was set (milliseconds). The agents carry it to the cluster's Node, where the robot's
	// model Addon converges on it.
	RobotPowerLabel = "rlark.io/robot-power"
	// RobotPowerSetAnnotation says beside it who set it last, and when.
	RobotPowerSetAnnotation = "rlark.io/robot-power-set"
)

const robotPowerRefused = "a robot's desired power (label " + RobotPowerLabel + ") is set with PUT /api/v1/rlinf.io/v1alpha1/robots/power"

const (
	powerTimeout = 10 * time.Second
	// homeTimeout is the permit's life: the start of a press held up longer is not sent. The robot refuses for 5 s after
	// a stop, so no press made before the stop starts a movement after it.
	homeTimeout                                   = 3 * time.Second
	stopTimeout, stopAttemptTimeout, stopAttempts = 5 * time.Second, 1500 * time.Millisecond, 3
	stopRetryAfter                                = 250 * time.Millisecond
)

type robotRef struct {
	Namespace string `json:"namespace" binding:"required"`
	Name      string `json:"name" binding:"required"`
	NodeUID   string `json:"node_uid,omitempty"`
}

// robotResult is what became of one robot: an HTTP status, and why when it was not done.
type robotResult struct {
	robotRef
	Status int    `json:"status"`
	Reason string `json:"reason"`
}

// RegisterRobots mounts what is asked of several robots at once; one robot is a list of one.
func (r ControlRoutes) RegisterRobots(robots gin.IRouter, requireOperator gin.HandlerFunc) {
	robots.PUT("/power", requireOperator, r.setPower)
	robots.POST("/pose", requireOperator, r.pose)
}

// batch does one thing to every robot, all started together: one that fails or hangs delays no other.
func batch(robots []robotRef, do func(robotRef) (int, string)) []robotResult {
	results := make([]robotResult, len(robots))
	var group sync.WaitGroup
	for i, robot := range robots {
		group.Go(func() {
			status, reason := do(robot)
			results[i] = robotResult{robot, status, reason}
		})
	}
	group.Wait()
	return results
}

// robotNode reads a robot's Node; the reason is empty when the caller may act on it (allows nil: on any).
func (r ControlRoutes) robotNode(ctx context.Context, robot robotRef, allows func(metav1.Object) bool) (*rlarkv1alpha1.Node, int, string) {
	node, err := r.GetNode(ctx, robot.Namespace, robot.Name)
	if apierrors.IsNotFound(err) || err == nil && allows != nil && !allows(node) {
		return nil, http.StatusNotFound, "not_found"
	}
	if err != nil {
		status, reason := kubeFailure(err)
		return nil, status, reason
	}
	return node, http.StatusOK, ""
}

// undriven says why RLark may not move a robot: its vendor holds it, or it has no power service.
func undriven(node *rlarkv1alpha1.Node) (int, string) {
	if node.Labels[RobotHolderLabel] == RobotHeldVendor {
		return http.StatusConflict, "held_by_vendor"
	}
	if _, found := node.Labels[RobotPowerStateLabel]; !found {
		return http.StatusConflict, "no_power_service"
	}
	return http.StatusOK, ""
}

// unpowerable says why a robot's desired power may not be set. It is a label its power service applies once it runs,
// so a robot just taken over, whose service has not reported on its new Node yet, takes one as well.
func unpowerable(node *rlarkv1alpha1.Node) (int, string) {
	if node.Labels["rlark.io/robot-model"] != "" && node.Labels[RobotHolderLabel] != RobotHeldVendor {
		return http.StatusOK, ""
	}
	return undriven(node)
}

func kubeFailure(err error) (int, string) {
	var refused apierrors.APIStatus
	if errors.As(err, &refused) {
		return int(refused.Status().Code), err.Error()
	}
	return http.StatusBadGateway, err.Error()
}

// setPower answers PUT /api/v1/rlinf.io/v1alpha1/robots/power: the one way robots' desired power is set. It writes each
// Node's label, with the time the request came so that the same state set again is a new value, and who set it; every
// robot is in the audit log with the actor. The Node's own PATCH and PUT refuse the label, so that no change of it goes
// unrecorded. What was asked is written even if the caller goes away meanwhile.
func (r ControlRoutes) setPower(c *gin.Context) {
	received := time.Now().UTC()
	var request struct {
		Desired string     `json:"desired" binding:"oneof=off powered ready"`
		Robots  []robotRef `json:"robots" binding:"required,dive"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "desired must be off, powered or ready, and robots a list of {namespace, name}")
		return
	}
	allows, ok := r.TenantScope(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), powerTimeout)
	defer cancel()
	actor := r.Actor(c)
	c.JSON(http.StatusOK, batch(request.Robots, func(robot robotRef) (int, string) {
		status, reason, was := r.setRobotPower(ctx, robot, allows, request.Desired, actor, received)
		log.FromContext(ctx).WithName("audit").Info("robot power", "action", "set", "actor", actor, "namespace", robot.Namespace, "node", robot.Name,
			"desired", request.Desired, "was", was, "status", status, "reason", reason)
		return status, reason
	}))
}

// setRobotPower writes the label on the version of the Node it judged, so that a request that came earlier but is
// written late is refused and does not undo a later one.
func (r ControlRoutes) setRobotPower(ctx context.Context, robot robotRef, allows func(metav1.Object) bool, desired, actor string, received time.Time) (status int, reason, was string) {
	for { // the robot's own reports are written to the same Node: a conflict is judged anew until ctx ends
		var node *rlarkv1alpha1.Node
		if node, status, reason = r.robotNode(ctx, robot, allows); reason != "" {
			return status, reason, was
		}
		if status, reason = unpowerable(node); reason != "" {
			return status, reason, was
		}
		was = node.Labels[RobotPowerLabel]
		_, at, _ := strings.Cut(was, ".")
		if set, _ := strconv.ParseInt(at, 10, 64); set > received.UnixMilli() {
			return http.StatusConflict, "superseded", was
		}
		record, _ := json.Marshal(map[string]string{"desired": desired, "by": actor, "at": received.Format(time.RFC3339)})
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
			"resourceVersion": node.ResourceVersion,
			"labels":          map[string]string{RobotPowerLabel: fmt.Sprintf("%s.%d", desired, received.UnixMilli())},
			"annotations":     map[string]string{RobotPowerSetAnnotation: string(record)},
		}})
		_, err := r.PatchNode(ctx, robot.Namespace, robot.Name, patch)
		if err == nil {
			return http.StatusOK, "", was
		}
		status, reason = kubeFailure(err)
		if !apierrors.IsConflict(err) {
			return status, reason, was
		}
	}
}

// pose answers POST /api/v1/rlinf.io/v1alpha1/robots/pose: home (初始姿势) in one press and its stop, commands and no
// desired state. Each reaches the robot's power service on the robot's Unix socket through the server and that node's
// own Agent. Every robot is in the audit log with the actor.
func (r ControlRoutes) pose(c *gin.Context) {
	var request struct {
		Action    string     `json:"action" binding:"oneof=home stop roll_call roll_call_stop roll_call_status"`
		Robots    []robotRef `json:"robots" binding:"required,dive"`
		RequestID string     `json:"request_id"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "a supported pose action and a list of robots are required")
		return
	}
	allows, ok := r.TenantScope(c)
	if !ok {
		return
	}
	if request.Action != "home" && request.Action != "stop" {
		r.rollCall(c, request.Action, request.RequestID, request.Robots, allows)
		return
	}
	do := r.home
	if request.Action == "stop" {
		do = r.stop
	}
	ctx, actor := c.Request.Context(), r.Actor(c)
	c.JSON(http.StatusOK, batch(request.Robots, func(robot robotRef) (int, string) {
		status, reason := do(ctx, robot, allows, actor)
		log.FromContext(ctx).WithName("audit").Info("robot pose", "action", request.Action, "actor", actor, "namespace", robot.Namespace, "node", robot.Name,
			"status", status, "reason", reason)
		return status, reason
	}))
}

// home has the robot permit a movement and then starts it on the permit. It ends with the caller's request: what was
// not sent to the robot yet when the caller went away is not sent any more.
func (r ControlRoutes) home(ctx context.Context, robot robotRef, allows func(metav1.Object) bool, actor string) (int, string) {
	ctx, cancel := context.WithTimeout(ctx, homeTimeout)
	defer cancel()
	node, status, reason := r.robotNode(ctx, robot, allows)
	if reason == "" {
		status, reason = undriven(node)
	}
	if status == http.StatusNotFound || status == http.StatusConflict {
		return status, reason
	}
	if reason != "" { // not the management API's own status: its 504 would say that the robot may move
		return http.StatusBadGateway, "not_started: " + reason
	}
	check := r.askPose(ctx, robot, actor, map[string]any{"action": "check"})
	if check.status == http.StatusConflict {
		return check.status, check.Reason
	}
	if check.status != http.StatusOK || ctx.Err() != nil {
		return http.StatusBadGateway, "not_started: " + check.failure
	}
	start := r.askPose(ctx, robot, actor, map[string]any{"action": "start", "before": check.Before})
	if start.status == http.StatusAccepted || start.status == http.StatusConflict {
		return start.status, start.Reason
	}
	// The robot may have taken the start although its answer did not come back.
	return http.StatusGatewayTimeout, "unknown: " + start.failure
}

// stop tells the robot until it says it took it. It reads no Node for a caller whom every robot is open to, so that it
// goes out while the management plane is slow, and asks nothing about who holds the robot.
func (r ControlRoutes) stop(ctx context.Context, robot robotRef, allows func(metav1.Object) bool, actor string) (int, string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if allows != nil {
		if _, status, reason := r.robotNode(ctx, robot, allows); reason != "" {
			return status, reason
		}
	}
	var stopped poseAnswer
	for attempt := range stopAttempts {
		if attempt > 0 {
			time.Sleep(stopRetryAfter)
		}
		attemptCtx, done := context.WithTimeout(ctx, stopAttemptTimeout)
		stopped = r.askPose(attemptCtx, robot, actor, map[string]any{"action": "stop"})
		done()
		if stopped.status == http.StatusOK {
			return http.StatusOK, ""
		}
	}
	return http.StatusBadGateway, "unconfirmed: " + stopped.failure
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

func (r ControlRoutes) askPose(ctx context.Context, robot robotRef, actor string, request map[string]any) (answer poseAnswer) {
	body, _ := json.Marshal(request)
	response, err := r.ForwardPose(ctx, strings.TrimPrefix(robot.Namespace, apis.RLarkAgentNamespacePrefix), robot.Name, actor, body)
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

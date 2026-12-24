package stations

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/robotbatch"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

type (
	robotRef    = robotbatch.Ref
	robotResult = robotbatch.Result
)

// robotOutcome is the HTTP status of what was asked of one robot, and why when it was not done.
type robotOutcome struct {
	Status int
	Reason string
}

// refusedOutcome is the refusal as one robot's of a batch, whose answer has no error code.
func refusedOutcome(refused *refuse.Refusal) robotOutcome {
	return robotOutcome{refused.Status, refused.Message}
}

// RobotRoutes is what is asked of several robots at once: their power and their pose. One robot is a list of one.
type RobotRoutes struct {
	NodeStore
	// TenantScope says which Nodes the caller may act on (nil: any), or answers the request itself and says not ok.
	TenantScope  func(*gin.Context) (allows func(metav1.Object) bool, ok bool)
	Actor        func(*gin.Context) string
	RespondError func(*gin.Context, error)
	// ValidateRobot refuses a Node that is not the robot of that Node UID, on the management plane and in its cluster.
	ValidateRobot func(context.Context, *rlarkv1alpha1.Node, string) error
	ForwardPose   func(context.Context, string, string, string, []byte) (*http.Response, error)
}

// Register mounts the robots' routes with the caller's shared operator middleware.
func (r RobotRoutes) Register(robots gin.IRouter, requireOperator gin.HandlerFunc) {
	robots.PUT("/power", requireOperator, r.setPower)
	robots.POST("/pose", requireOperator, r.pose)
}

// robotCaller is who asks something of robots, and which of their Nodes it may act on (nil: any).
type robotCaller struct {
	actor  string
	allows func(metav1.Object) bool
}

// caller reads who asks, or answers the request itself and says not ok.
func (r RobotRoutes) caller(c *gin.Context) (robotCaller, bool) {
	allows, ok := r.TenantScope(c)
	return robotCaller{actor: r.Actor(c), allows: allows}, ok
}

// batch does one thing to every robot, all started together: one that fails or hangs delays no other.
func batch(robots []robotRef, do func(robotRef) robotOutcome) []robotResult {
	results := make([]robotResult, len(robots))
	var group sync.WaitGroup
	for i, robot := range robots {
		group.Go(func() {
			outcome := do(robot)
			results[i] = robotResult{Ref: robot, Status: outcome.Status, Reason: outcome.Reason}
		})
	}
	group.Wait()
	return results
}

// robotNode reads a robot's Node, or says why the caller may not act on it.
func (r RobotRoutes) robotNode(ctx context.Context, caller robotCaller, robot robotRef) (*rlarkv1alpha1.Node, *refuse.Refusal) {
	node, err := r.GetNode(ctx, robot.Namespace, robot.Name)
	if err != nil {
		return nil, nodeFailure(err)
	}
	return node, caller.denied(node)
}

var noSuchRobot = refuse.New(http.StatusNotFound, "", "not_found")

// denied refuses a Node that is not the caller's as one that is not there.
func (caller robotCaller) denied(node *rlarkv1alpha1.Node) *refuse.Refusal {
	if caller.allows != nil && !caller.allows(node) {
		return noSuchRobot
	}
	return nil
}

// nodeFailure is why a robot's Node was not read or written.
func nodeFailure(err error) *refuse.Refusal {
	if apierrors.IsNotFound(err) {
		return noSuchRobot
	}
	return kubeFailure(err)
}

// undriven says why RLark may not move a robot: its vendor holds it, or it has no power service.
func undriven(node *rlarkv1alpha1.Node) *refuse.Refusal {
	if stationv1alpha1.VendorHolds(node.Labels) {
		return refuse.New(http.StatusConflict, refuse.InvalidRequest, "held_by_vendor")
	}
	if _, found := node.Labels[stationv1alpha1.RobotPowerStateLabel]; !found {
		return refuse.New(http.StatusConflict, refuse.InvalidRequest, "no_power_service")
	}
	return nil
}

// kubeFailure is a refusal as it is, or a Kubernetes API's error with the status it answered, 502 when none came.
func kubeFailure(err error) *refuse.Refusal {
	if refused, ok := errors.AsType[*refuse.Refusal](err); ok {
		return refused
	}
	var answered apierrors.APIStatus
	if errors.As(err, &answered) {
		return refuse.New(int(answered.Status().Code), "", err.Error())
	}
	return refuse.Unavailable(err.Error())
}

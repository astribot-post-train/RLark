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

// robotOutcome is the HTTP status of what was asked of one robot, and why when it was not done. As a pointer it is a
// refusal; nil lets the request go on.
type robotOutcome struct {
	status int
	reason string
}

// RobotRoutes is what is asked of several robots at once: their power and their pose. One robot is a list of one.
type RobotRoutes struct {
	NodeStore
	// TenantScope says which Nodes the caller may act on (nil: any), or answers the request itself and says not ok.
	TenantScope         func(*gin.Context) (allows func(metav1.Object) bool, ok bool)
	Actor               func(*gin.Context) string
	RespondError        func(*gin.Context, int, ErrorKind, string)
	ValidateRobot       func(context.Context, *rlarkv1alpha1.Node, string) error
	ValidateMemberRobot func(context.Context, string, string, string) error
	ForwardPose         func(context.Context, string, string, string, []byte) (*http.Response, error)
}

// Register mounts the robots' routes with the caller's shared operator middleware.
func (r RobotRoutes) Register(robots gin.IRouter, requireOperator gin.HandlerFunc) {
	robots.PUT("/power", requireOperator, r.setPower)
	robots.POST("/pose", requireOperator, r.pose)
}

// batch does one thing to every robot, all started together: one that fails or hangs delays no other.
func batch(robots []robotRef, do func(robotRef) robotOutcome) []robotResult {
	results := make([]robotResult, len(robots))
	var group sync.WaitGroup
	for i, robot := range robots {
		group.Go(func() {
			outcome := do(robot)
			results[i] = robotResult{robot, outcome.status, outcome.reason}
		})
	}
	group.Wait()
	return results
}

// robotNode reads a robot's Node, or says why the caller may not act on it (allows nil: on any).
func (r RobotRoutes) robotNode(ctx context.Context, robot robotRef, allows func(metav1.Object) bool) (*rlarkv1alpha1.Node, *robotOutcome) {
	node, err := r.GetNode(ctx, robot.Namespace, robot.Name)
	if apierrors.IsNotFound(err) || err == nil && allows != nil && !allows(node) {
		return nil, &robotOutcome{http.StatusNotFound, "not_found"}
	}
	if err != nil {
		return nil, kubeFailure(err)
	}
	return node, nil
}

// undriven says why RLark may not move a robot: its vendor holds it, or it has no power service.
func undriven(node *rlarkv1alpha1.Node) *robotOutcome {
	if node.Labels[RobotHolderLabel] == RobotHeldVendor {
		return &robotOutcome{http.StatusConflict, "held_by_vendor"}
	}
	if _, found := node.Labels[RobotPowerStateLabel]; !found {
		return &robotOutcome{http.StatusConflict, "no_power_service"}
	}
	return nil
}

func kubeFailure(err error) *robotOutcome {
	var refused apierrors.APIStatus
	if errors.As(err, &refused) {
		return &robotOutcome{int(refused.Status().Code), err.Error()}
	}
	return &robotOutcome{http.StatusBadGateway, err.Error()}
}

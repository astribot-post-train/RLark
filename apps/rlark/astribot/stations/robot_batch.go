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

func kubeFailure(err error) (int, string) {
	var refused apierrors.APIStatus
	if errors.As(err, &refused) {
		return int(refused.Status().Code), err.Error()
	}
	return http.StatusBadGateway, err.Error()
}

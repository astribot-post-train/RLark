package stations

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// ControlRoutes binds the station operations to the Gateway’s node store and authorization.
type ControlRoutes struct {
	GetNode       func(context.Context, string, string) (*rlarkv1alpha1.Node, error)
	ListNodes     func(context.Context, string, metav1.ListOptions) (*rlarkv1alpha1.NodeList, error)
	PatchNode     func(context.Context, string, string, []byte) (*rlarkv1alpha1.Node, error)
	Admissions    func(string) dynamic.ResourceInterface
	AuthorizeNode func(*gin.Context, string, string) bool
	// TenantScope says which Nodes the caller may act on (nil: any), or answers the request itself and says not ok.
	TenantScope             func(*gin.Context) (allows func(metav1.Object) bool, ok bool)
	Actor                   func(*gin.Context) string
	IsOperator              func(*gin.Context) bool
	RespondError            func(*gin.Context, int, ErrorKind, string)
	RespondErrorWithDetails func(*gin.Context, int, ErrorKind, string, map[string]any)
	RespondKubeError        func(*gin.Context, string, error)
	RespondWriteError       func(*gin.Context, error)
	ValidateRobot           func(context.Context, *rlarkv1alpha1.Node, string) error
	ValidateMemberRobot     func(context.Context, string, string, string) error
	ForwardPose             func(context.Context, string, string, string, []byte) (*http.Response, error)
}

// Register mounts the station operations with the caller’s shared operator middleware.
func (r ControlRoutes) Register(nodes gin.IRouter, requireOperator gin.HandlerFunc) {
	nodes.PUT("/:name/station-mark", requireOperator, r.setMark)
	nodes.PUT("/:name/robot-call", requireOperator, r.setCall)
	nodes.PUT("/:name/robot-call-mute", requireOperator, r.setCallMute)
	nodes.PUT("/:name/robot-pose", requireOperator, r.setPose)
	nodes.POST("/:name/robot-restart", r.notHeld, r.restart)
	nodes.PUT("/:name/station", requireOperator, r.setName)
	nodes.PUT("/:name/robot-claim", r.notHeld, r.claim)
	nodes.DELETE("/:name/robot-claim", r.release)
}

// RobotHolderLabel is who drives a robot: its vendor's software or RLark.
const RobotHolderLabel, RobotHeldVendor, RobotHeldRLark = "rlark.io/robot-holder", "vendor", "rlark"

// notHeld refuses what drives a robot while its vendor holds it.
func (r ControlRoutes) notHeld(c *gin.Context) {
	node, err := r.GetNode(c.Request.Context(), c.Query("namespace"), c.Param("name"))
	if err == nil && node.GetLabels()[RobotHolderLabel] == RobotHeldVendor {
		r.RespondError(c, http.StatusConflict, InvalidRequest, "the robot is held by its vendor: RLark does not drive it")
		c.Abort()
	}
}

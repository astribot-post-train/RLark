package stations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// NodeStore is the Gateway's store of management Nodes.
type NodeStore struct {
	GetNode   func(context.Context, string, string) (*rlarkv1alpha1.Node, error)
	ListNodes func(context.Context, string, metav1.ListOptions) (*rlarkv1alpha1.NodeList, error)
	PatchNode func(context.Context, string, string, []byte) (*rlarkv1alpha1.Node, error)
}

// ControlRoutes binds what is asked of one robot's Node to the Gateway's node store and authorization.
type ControlRoutes struct {
	NodeStore
	Admissions              func(string) dynamic.ResourceInterface
	AuthorizeNode           func(*gin.Context, string, string) bool
	Actor                   func(*gin.Context) string
	IsOperator              func(*gin.Context) bool
	RespondError            ErrorResponder
	RespondErrorWithDetails func(*gin.Context, int, ErrorKind, string, map[string]any)
	RespondKubeError        func(*gin.Context, string, error)
	RespondWriteError       func(*gin.Context, error)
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

// RobotIDLabel is a robot's number on its Node, next to its model (stationv1alpha1.RobotModelLabel); a node without a
// number is no robot.
const RobotIDLabel = "rlark.io/robot-id"

// RobotHolderLabel is who drives a robot: its vendor's software or RLark.
const RobotHolderLabel, RobotHeldVendor, RobotHeldRLark = stationv1alpha1.RobotHolderLabel, stationv1alpha1.RobotHeldVendor, stationv1alpha1.RobotHeldRLark

// HeldByVendor says whether a Node is of a robot its vendor holds: no agent runs on it, and station-controller
// beats for it while its tunnel answers.
func HeldByVendor(node *rlarkv1alpha1.Node) bool {
	return node.Labels[RobotHolderLabel] == RobotHeldVendor && node.Status.KubernetesNodeUID == ""
}

// notRobot refuses what only a robot's Node takes.
func notRobot(node *rlarkv1alpha1.Node) *refusal {
	if node.Labels[RobotIDLabel] == "" {
		return refuse(http.StatusBadRequest, InvalidRequest, "the node is not a robot")
	}
	return nil
}

// notHeld refuses what drives a robot while its vendor holds it.
func (r ControlRoutes) notHeld(c *gin.Context) {
	node, err := r.GetNode(c.Request.Context(), c.Query("namespace"), c.Param("name"))
	if err == nil && node.Labels[RobotHolderLabel] == RobotHeldVendor {
		r.RespondError(c, http.StatusConflict, InvalidRequest, "the robot is held by its vendor: RLark does not drive it")
		c.Abort()
	}
}

// nodeWrite is what a station route writes on a robot's Node: the patch's metadata (nil: the Node is as asked, and
// nothing is written), the reply (nil: the patched Node) and the request's fields in the audit log.
type nodeWrite struct {
	metadata map[string]any
	reply    any
	audit    []any
}

// patchAt is the merge patch of metadata that applies only to the object at resourceVersion.
func patchAt(resourceVersion string, metadata map[string]any) []byte {
	metadata["resourceVersion"] = resourceVersion
	patch, _ := json.Marshal(map[string]any{"metadata": metadata})
	return patch
}

// desiredRecord is the annotation beside a robot's desired state: what it is, who set it and when.
func desiredRecord(desired, by string, at time.Time) string {
	record, _ := json.Marshal(map[string]string{"desired": desired, "by": by, "at": at.UTC().Format(time.RFC3339)})
	return string(record)
}

// fail answers a request that was not done: a refusal as it says, another error as the management API's.
func (r ControlRoutes) fail(c *gin.Context, err error) {
	if refused, ok := errors.AsType[*refusal](err); ok {
		r.RespondErrorWithDetails(c, refused.status, refused.kind, refused.message, refused.details)
		return
	}
	r.RespondKubeError(c, err.Error(), err)
}

// writeNode judges the Node with decide and writes its metadata at the version decide saw, so of two writers
// of one version the API server refuses the second; on that conflict it reads and decides once more. Every
// write is audited as what.
func (r ControlRoutes) writeNode(c *gin.Context, what string, decide func(*rlarkv1alpha1.Node) (nodeWrite, *refusal)) {
	ctx, name, namespace := c.Request.Context(), c.Param("name"), c.Query("namespace")
	for attempt := 0; ; attempt++ {
		existing, err := r.GetNode(ctx, namespace, name)
		if err != nil {
			r.fail(c, err)
			return
		}
		write, refused := decide(existing)
		if refused != nil {
			r.fail(c, refused)
			return
		}
		if write.metadata == nil {
			c.JSON(http.StatusOK, write.reply)
			return
		}
		result, err := r.PatchNode(ctx, namespace, name, patchAt(existing.ResourceVersion, write.metadata))
		if apierrors.IsConflict(err) && attempt == 0 {
			continue
		}
		log.FromContext(ctx).WithName("audit").Info(what, append([]any{"actor", r.Actor(c), "namespace", namespace, "node", name},
			append(write.audit, "set", err == nil)...)...)
		if err != nil {
			r.RespondWriteError(c, err)
			return
		}
		if write.reply == nil {
			write.reply = result
		}
		c.JSON(http.StatusOK, write.reply)
		return
	}
}

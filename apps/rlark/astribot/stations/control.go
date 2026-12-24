package stations

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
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
	Admissions        func(string) dynamic.ResourceInterface
	AuthorizeNode     func(*gin.Context, string, string) bool
	Actor             func(*gin.Context) string
	IsOperator        func(*gin.Context) bool
	RespondFailure    func(*gin.Context, string, error)
	RespondWriteError func(*gin.Context, error)
}

// Register mounts the station operations with the caller’s shared operator middleware.
func (r ControlRoutes) Register(nodes gin.IRouter, requireOperator gin.HandlerFunc) {
	nodes.PUT("/:name/station-mark", requireOperator, r.setMark)
	nodes.PUT("/:name/robot-call", requireOperator, r.setSwitch("active", robotCall))
	nodes.PUT("/:name/robot-call-mute", requireOperator, r.setSwitch("muted", robotCallMute))
	nodes.PUT("/:name/robot-pose", requireOperator, r.setPose)
	nodes.POST("/:name/robot-restart", r.notHeld, r.restart)
	nodes.PUT("/:name/station", requireOperator, r.setName)
	nodes.PUT("/:name/robot-claim", r.notHeld, r.claim)
	nodes.DELETE("/:name/robot-claim", r.release)
}

// RobotIDLabel is a robot's number on its Node, next to its model (stationv1alpha1.RobotModelLabel); a node without a
// number is no robot.
const RobotIDLabel = "rlark.io/robot-id"

// HeldByVendor says whether a Node is of a robot its vendor holds: no agent runs on it, and station-controller
// beats for it while its tunnel answers.
func HeldByVendor(node *rlarkv1alpha1.Node) bool {
	return stationv1alpha1.VendorHolds(node.Labels) && node.Status.KubernetesNodeUID == ""
}

// notRobot refuses what only a robot's Node takes.
func notRobot(node *rlarkv1alpha1.Node) *refuse.Refusal {
	if node.Labels[RobotIDLabel] == "" {
		return refuse.Invalid("the node is not a robot")
	}
	return nil
}

// notHeld refuses what drives a robot while its vendor holds it.
func (r ControlRoutes) notHeld(c *gin.Context) {
	node, err := r.GetNode(c.Request.Context(), c.Query("namespace"), c.Param("name"))
	if err == nil && stationv1alpha1.VendorHolds(node.Labels) {
		r.fail(c, refuse.New(http.StatusConflict, refuse.InvalidRequest, "the robot is held by its vendor: RLark does not drive it"))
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

// fail answers a request that was not done: a refusal as it says, another error as the management API's.
func (r ControlRoutes) fail(c *gin.Context, err error) {
	r.RespondFailure(c, err.Error(), err)
}

// writeJudged writes the metadata judge makes of a Node, or of the failure to read it, at the version it was read at: of
// two writers of one version the API server refuses the second. On that conflict it reads and judges anew, at most
// retries times. Nothing is written without metadata.
func (s NodeStore) writeJudged(ctx context.Context, namespace, name string, retries int,
	judge func(*rlarkv1alpha1.Node, error) (map[string]any, error)) (*rlarkv1alpha1.Node, error) {
	for attempt := 0; ; attempt++ {
		node, err := s.GetNode(ctx, namespace, name)
		metadata, err := judge(node, err)
		if err != nil || metadata == nil {
			return nil, err
		}
		written, err := s.PatchNode(ctx, namespace, name, patchAt(node.ResourceVersion, metadata))
		if !apierrors.IsConflict(err) || attempt == retries {
			return written, err
		}
	}
}

// writeNode answers with the Node as decide has it written (writeJudged). Every write is audited as what.
func (r ControlRoutes) writeNode(c *gin.Context, what string, decide func(*rlarkv1alpha1.Node) (nodeWrite, *refuse.Refusal)) {
	var write nodeWrite
	node, err := r.writeJudged(c.Request.Context(), c.Query("namespace"), c.Param("name"), 1,
		func(existing *rlarkv1alpha1.Node, err error) (map[string]any, error) {
			write = nodeWrite{}
			if err != nil {
				return nil, err
			}
			var refused *refuse.Refusal
			if write, refused = decide(existing); refused != nil {
				return nil, refused
			}
			return write.metadata, nil
		})
	switch {
	case write.metadata != nil:
		r.answerWrite(c, what, write, node, err)
	case err != nil:
		r.fail(c, err)
	default:
		c.JSON(http.StatusOK, write.reply)
	}
}

// answerWrite audits the write of the request's Node as what and answers with its reply, or why the API refused it.
func (r ControlRoutes) answerWrite(c *gin.Context, what string, write nodeWrite, node *rlarkv1alpha1.Node, err error) {
	log.FromContext(c.Request.Context()).WithName("audit").Info(what, slices.Concat(
		[]any{"actor", r.Actor(c), "namespace", c.Query("namespace"), "node", c.Param("name")}, write.audit, []any{"set", err == nil})...)
	if err != nil {
		r.RespondWriteError(c, err)
		return
	}
	if write.reply == nil {
		write.reply = node
	}
	c.JSON(http.StatusOK, write.reply)
}

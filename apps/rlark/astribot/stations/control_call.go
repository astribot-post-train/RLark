package stations

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// RobotCallAnnotation marks a robot as manually called ("true").
const RobotCallAnnotation = "rlark.io/robot-call"

// RobotCallMuteLabel is the desired call voice state on a robot Node: "true" means all calls (manual and repair)
// light the red lamp without voice; unset means calls play voice. Synced downward by cluster-agent as rlark.io/robot-*.
const RobotCallMuteLabel = "rlark.io/robot-call-mute"

// RobotPoseLabel is the desired pose on a robot Node: "home.<unix seconds>" means continuously reconcile the robot to
// HOME when idle and ready; unset means any pose is allowed. Each press is a new value: a robot that left its desired
// home (taken over by external control or a Run) takes it up again only for a value set after. Synced downward by
// cluster-agent as rlark.io/robot-*.
const RobotPoseLabel = "rlark.io/robot-pose"

func (r ControlRoutes) setCall(c *gin.Context) {
	var request struct {
		Active *bool `json:"active"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Active == nil {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "active must be true or false")
		return
	}
	want := ""
	if *request.Active {
		want = "true"
	}
	r.setRobotNode(c, "robot call", RobotCallAnnotation, false, want, nil)
}

func (r ControlRoutes) setCallMute(c *gin.Context) {
	var request struct {
		Muted *bool `json:"muted"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Muted == nil {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "muted must be true or false")
		return
	}
	want := ""
	if *request.Muted {
		want = "true"
	}
	r.setRobotNode(c, "robot call mute", RobotCallMuteLabel, true, want, nil)
}

func (r ControlRoutes) setPose(c *gin.Context) {
	var request struct {
		Desired *string `json:"desired"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Desired == nil || (*request.Desired != "" && *request.Desired != "home") {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "desired must be \"home\" or \"\"")
		return
	}
	// A home desire moves the robot later, whenever it is idle: only a robot RLark drives may carry it.
	var judge func(*rlarkv1alpha1.Node) (int, string)
	if *request.Desired != "" {
		judge = undriven
	}
	want := *request.Desired
	if want != "" {
		want = fmt.Sprintf("home.%d", time.Now().Unix())
	}
	r.setRobotNode(c, "robot pose", RobotPoseLabel, true, want, judge)
}

// setRobotNode sets a robot Node's label or annotation key to want (removed for ""), with who set it and when in
// the annotation <key>-set. It judges and writes the same version of the Node, once more on a conflict; judge, when
// set, may refuse the write. The request goes in the audit log as what, with its actor.
func (r ControlRoutes) setRobotNode(c *gin.Context, what, key string, label bool, want string, judge func(*rlarkv1alpha1.Node) (int, string)) {
	ctx, name, namespace := c.Request.Context(), c.Param("name"), c.Query("namespace")
	if !r.AuthorizeNode(c, namespace, name) {
		return
	}
	actor := r.Actor(c)
	for attempt := 0; ; attempt++ {
		existing, err := r.GetNode(ctx, namespace, name)
		if err != nil {
			r.RespondKubeError(c, err.Error(), err)
			return
		}
		if existing.Labels["rlark.io/robot-id"] == "" {
			r.RespondError(c, http.StatusBadRequest, InvalidRequest, "the node is not a robot")
			return
		}
		current := existing.Annotations[key]
		if label {
			current = existing.Labels[key]
		}
		if current == want {
			c.JSON(http.StatusOK, existing)
			return
		}
		if judge != nil {
			if status, reason := judge(existing); reason != "" {
				r.RespondError(c, status, InvalidRequest, reason)
				return
			}
		}
		var value any
		if want != "" {
			value = want
		}
		record, _ := json.Marshal(map[string]string{"desired": want, "by": actor, "at": time.Now().UTC().Format(time.RFC3339)})
		annotations := map[string]any{key + "-set": string(record)}
		metadata := map[string]any{"resourceVersion": existing.ResourceVersion, "annotations": annotations}
		if label {
			metadata["labels"] = map[string]any{key: value}
		} else {
			annotations[key] = value
		}
		patch, _ := json.Marshal(map[string]any{"metadata": metadata})
		result, err := r.PatchNode(ctx, namespace, name, patch)
		if apierrors.IsConflict(err) && attempt == 0 {
			continue
		}
		log.FromContext(ctx).WithName("audit").Info(what, "actor", actor, "namespace", namespace, "node", name, "desired", want, "set", err == nil)
		if err != nil {
			r.RespondWriteError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
		return
	}
}

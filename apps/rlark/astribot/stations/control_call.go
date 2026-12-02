package stations

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// RobotCallAnnotation marks a robot as manually called ("true" or legacy "silent").
const RobotCallAnnotation = "rlark.io/robot-call"

// RobotCallMuteLabel is the desired call voice state on a robot Node: "true" means all calls (manual and repair)
// light the red lamp without voice; unset means calls play voice. Synced downward by cluster-agent as rlark.io/robot-*.
const RobotCallMuteLabel = "rlark.io/robot-call-mute"

// RobotPoseLabel is the desired pose on a robot Node: "home" means continuously reconcile the robot to HOME when
// idle and ready; unset means any pose is allowed. Synced downward by cluster-agent as rlark.io/robot-*.
// RobotPoseSetAnnotation says beside it who set it last, and when.
const RobotPoseLabel, RobotPoseSetAnnotation = "rlark.io/robot-pose", "rlark.io/robot-pose-set"

func (r ControlRoutes) setCall(c *gin.Context) {
	var request struct {
		Active *bool `json:"active"`
		Silent bool  `json:"silent"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Active == nil {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "active must be true or false")
		return
	}
	ctx, name, namespace := c.Request.Context(), c.Param("name"), c.Query("namespace")
	if !r.AuthorizeNode(c, namespace, name) {
		return
	}
	actor := r.Actor(c)
	want := ""
	if *request.Active && request.Silent {
		want = "silent"
	} else if *request.Active {
		want = "true"
	} else if request.Silent {
		want = "muted"
	}
	for attempt := 0; ; attempt++ {
		existing, err := r.GetNode(ctx, namespace, name)
		if err != nil {
			r.RespondKubeError(c, err.Error(), err)
			return
		}
		if existing.GetLabels()["rlark.io/robot-id"] == "" {
			r.RespondError(c, http.StatusBadRequest, InvalidRequest, "the node is not a robot")
			return
		}
		if existing.GetAnnotations()[RobotCallAnnotation] == want {
			c.JSON(http.StatusOK, existing)
			return
		}
		var value any
		if want != "" {
			value = want
		}
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
			"resourceVersion": existing.GetResourceVersion(),
			"annotations":     map[string]any{RobotCallAnnotation: value},
		}})
		result, err := r.PatchNode(ctx, namespace, name, patch)
		if apierrors.IsConflict(err) && attempt == 0 {
			continue
		}
		log.FromContext(ctx).WithName("audit").Info("robot call", "actor", actor,
			"namespace", namespace, "node", name, "active", *request.Active, "silent", request.Silent, "set", err == nil)
		if err != nil {
			r.RespondWriteError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
		return
	}
}

func (r ControlRoutes) setCallMute(c *gin.Context) {
	var request struct {
		Muted *bool `json:"muted"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Muted == nil {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "muted must be true or false")
		return
	}
	ctx, name, namespace := c.Request.Context(), c.Param("name"), c.Query("namespace")
	if !r.AuthorizeNode(c, namespace, name) {
		return
	}
	actor := r.Actor(c)
	want := ""
	if *request.Muted {
		want = "true"
	}
	for attempt := 0; ; attempt++ {
		existing, err := r.GetNode(ctx, namespace, name)
		if err != nil {
			r.RespondKubeError(c, err.Error(), err)
			return
		}
		if existing.GetLabels()["rlark.io/robot-id"] == "" {
			r.RespondError(c, http.StatusBadRequest, InvalidRequest, "the node is not a robot")
			return
		}
		curCall := existing.GetAnnotations()[RobotCallAnnotation]
		// Normalize legacy "silent"/"muted" annotations so call state and mute state stay orthogonal.
		annPatch := map[string]any{}
		if curCall == "silent" {
			annPatch[RobotCallAnnotation] = "true"
		} else if curCall == "muted" {
			annPatch[RobotCallAnnotation] = nil
		}
		if existing.GetLabels()[RobotCallMuteLabel] == want && len(annPatch) == 0 {
			c.JSON(http.StatusOK, existing)
			return
		}
		var labelVal any
		if want != "" {
			labelVal = want
		}
		meta := map[string]any{
			"resourceVersion": existing.GetResourceVersion(),
			"labels":          map[string]any{RobotCallMuteLabel: labelVal},
		}
		if len(annPatch) > 0 {
			meta["annotations"] = annPatch
		}
		patch, _ := json.Marshal(map[string]any{"metadata": meta})
		result, err := r.PatchNode(ctx, namespace, name, patch)
		if apierrors.IsConflict(err) && attempt == 0 {
			continue
		}
		log.FromContext(ctx).WithName("audit").Info("robot call mute", "actor", actor,
			"namespace", namespace, "node", name, "muted", *request.Muted, "set", err == nil)
		if err != nil {
			r.RespondWriteError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
		return
	}
}

func (r ControlRoutes) setPose(c *gin.Context) {
	var request struct {
		Desired *string `json:"desired"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Desired == nil || (*request.Desired != "" && *request.Desired != "home") {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "desired must be \"home\" or \"\"")
		return
	}
	ctx, name, namespace := c.Request.Context(), c.Param("name"), c.Query("namespace")
	if !r.AuthorizeNode(c, namespace, name) {
		return
	}
	actor := r.Actor(c)
	want := *request.Desired
	for attempt := 0; ; attempt++ {
		existing, err := r.GetNode(ctx, namespace, name)
		if err != nil {
			r.RespondKubeError(c, err.Error(), err)
			return
		}
		if existing.GetLabels()["rlark.io/robot-id"] == "" {
			r.RespondError(c, http.StatusBadRequest, InvalidRequest, "the node is not a robot")
			return
		}
		if existing.GetLabels()[RobotPoseLabel] == want {
			c.JSON(http.StatusOK, existing)
			return
		}
		// A home desire moves the robot later, whenever it is idle: only one RLark drives may carry it.
		if status, reason := undriven(existing); want != "" && reason != "" {
			r.RespondError(c, status, InvalidRequest, reason)
			return
		}
		var labelVal any
		if want != "" {
			labelVal = want
		}
		record, _ := json.Marshal(map[string]string{"desired": want, "by": actor, "at": time.Now().UTC().Format(time.RFC3339)})
		patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
			"resourceVersion": existing.GetResourceVersion(),
			"labels":          map[string]any{RobotPoseLabel: labelVal},
			"annotations":     map[string]string{RobotPoseSetAnnotation: string(record)},
		}})
		result, err := r.PatchNode(ctx, namespace, name, patch)
		if apierrors.IsConflict(err) && attempt == 0 {
			continue
		}
		log.FromContext(ctx).WithName("audit").Info("robot pose", "actor", actor,
			"namespace", namespace, "node", name, "desired", want, "set", err == nil)
		if err != nil {
			r.RespondWriteError(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
		return
	}
}

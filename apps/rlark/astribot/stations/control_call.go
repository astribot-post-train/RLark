package stations

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// RobotCallAnnotation marks a robot's call and mute state: "true" a red lamp and a voice every 10 s,
// "silent" the red lamp alone, "muted" not manually called with global call voice muted (so repair calls stay silent).
const RobotCallAnnotation = "rlark.io/robot-call"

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

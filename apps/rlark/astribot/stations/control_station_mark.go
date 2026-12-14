package stations

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

const (
	StationMarkLabel      = "rlark.io/station-mark"
	StationMarkAnnotation = "rlark.io/station-mark-set"
	stationMarkRefused    = "a station mark is managed through PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/station-mark"
)

type StationMark struct {
	Mark   string    `json:"mark"`
	Reason string    `json:"reason"`
	By     string    `json:"by"`
	At     time.Time `json:"at"`
}

func (r ControlRoutes) setMark(c *gin.Context) {
	var request struct {
		Mark   *string `json:"mark"`
		Reason string  `json:"reason"`
		Holder string  `json:"holder"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Mark == nil {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "mark must be repair, disabled or an empty string")
		return
	}
	mark, reason := *request.Mark, strings.TrimSpace(request.Reason)
	if (mark != "" && mark != "repair" && mark != "disabled") || (mark != "" && reason == "") || len(reason) > 1000 {
		r.RespondError(c, http.StatusBadRequest, InvalidBody, "repair and disabled require a reason of up to 1000 bytes")
		return
	}
	if !r.AuthorizeNode(c, c.Query("namespace"), c.Param("name")) {
		return
	}
	actor := r.Actor(c)
	r.writeNode(c, "station mark", func(node *rlarkv1alpha1.Node) *nodeWrite {
		if node.Labels["rlark.io/robot-id"] == "" {
			r.RespondError(c, http.StatusBadRequest, InvalidRequest, "the node is not a robot")
			return nil
		}
		if claim, held := robotClaimOf(node); mark != "" && held && request.Holder != "" && claim.Holder != request.Holder {
			r.RespondErrorWithDetails(c, http.StatusConflict, RobotBusy, "the robot is held by "+claim.Holder, map[string]any{"current": claim})
			return nil
		}
		var previous StationMark
		_ = json.Unmarshal([]byte(node.Annotations[StationMarkAnnotation]), &previous)
		if node.Labels[StationMarkLabel] == mark && (mark == "" || previous.Reason == reason) {
			c.JSON(http.StatusOK, node)
			return nil
		}
		labels := map[string]any{StationMarkLabel: nil}
		annotations := map[string]any{StationMarkAnnotation: nil}
		if mark != "" {
			record, _ := json.Marshal(StationMark{Mark: mark, Reason: reason, By: actor, At: time.Now().UTC()})
			labels[StationMarkLabel], annotations[StationMarkAnnotation] = mark, string(record)
			// Mark and release are one update, so a racing acquisition cannot leave a marked robot claimed.
			labels[RobotClaimLabel], annotations[RobotClaimSetAnnotation] = nil, nil
		}
		return &nodeWrite{metadata: map[string]any{"labels": labels, "annotations": annotations}, audit: []any{"mark", mark, "reason", reason}}
	})
}

package stations

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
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

// valid says whether a station may get the mark: "" takes it away, the others need a reason.
func (mark StationMark) valid() bool {
	given := (mark.Mark == "repair" || mark.Mark == "disabled") && mark.Reason != ""
	return (mark.Mark == "" || given) && len(mark.Reason) <= 1000
}

// marked refuses a robot whose station is marked.
func marked(node *rlarkv1alpha1.Node) *refuse.Refusal {
	if mark := node.Labels[StationMarkLabel]; mark != "" {
		return busy("the station is marked "+mark, map[string]any{"mark": mark})
	}
	return nil
}

func (r ControlRoutes) setMark(c *gin.Context) {
	var request struct {
		Mark   *string `json:"mark"`
		Reason string  `json:"reason"`
		Holder string  `json:"holder"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Mark == nil {
		r.fail(c, refuse.Malformed("mark must be repair, disabled or an empty string"))
		return
	}
	next := StationMark{Mark: *request.Mark, Reason: strings.TrimSpace(request.Reason), By: r.Actor(c)}
	if !next.valid() {
		r.fail(c, refuse.Malformed("repair and disabled require a reason of up to 1000 bytes"))
		return
	}
	if !r.AuthorizeNode(c, c.Query("namespace"), c.Param("name")) {
		return
	}
	r.writeNode(c, "station mark", func(node *rlarkv1alpha1.Node) (nodeWrite, *refuse.Refusal) {
		next.At = time.Now().UTC()
		return next.on(node, request.Holder)
	})
}

// on is the mark on a robot's Node ("" takes it away), or why it cannot be. A holder, when given, may not mark a robot
// another one holds.
func (next StationMark) on(node *rlarkv1alpha1.Node, holder string) (nodeWrite, *refuse.Refusal) {
	if refused := notRobot(node); refused != nil {
		return nodeWrite{}, refused
	}
	claim := robotClaimOf(node)
	heldByAnother := claim != nil && holder != "" && claim.Holder != holder
	if next.Mark != "" && heldByAnother {
		return nodeWrite{}, claim.held()
	}
	var previous StationMark
	_ = json.Unmarshal([]byte(node.Annotations[StationMarkAnnotation]), &previous)
	if node.Labels[StationMarkLabel] == next.Mark && (next.Mark == "" || previous.Reason == next.Reason) {
		return nodeWrite{reply: node}, nil
	}
	labels := map[string]any{StationMarkLabel: nil}
	annotations := map[string]any{StationMarkAnnotation: nil}
	if next.Mark != "" {
		record, _ := json.Marshal(next)
		labels[StationMarkLabel], annotations[StationMarkAnnotation] = next.Mark, string(record)
		// Mark and release are one update, so a racing acquisition cannot leave a marked robot claimed.
		labels[RobotClaimLabel], annotations[RobotClaimSetAnnotation] = nil, nil
	}
	return nodeWrite{metadata: map[string]any{"labels": labels, "annotations": annotations},
		audit: []any{"mark", next.Mark, "reason", next.Reason}}, nil
}

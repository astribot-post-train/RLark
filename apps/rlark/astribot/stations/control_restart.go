package stations

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"k8s.io/apimachinery/pkg/util/validation"
)

// RobotRestartAnnotation is, on a robot's management Node, the last restart
// its claim holder asked for: {id, level, holder, by, at}. The agents carry it
// to the cluster's Node (pullManagementAnnotations), where the robot's power
// service runs each new id once and reports it in rlark.io/power.restart.
const (
	RobotRestartAnnotation = "rlark.io/robot-restart"
	robotRestartRefused    = "a robot's restart (annotation " + RobotRestartAnnotation +
		") is asked for with POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-restart"
)

type RobotRestart struct {
	ID     string    `json:"id"`
	Level  string    `json:"level"`
	Holder string    `json:"holder"`
	By     string    `json:"by"`
	At     time.Time `json:"at"`
}

type robotRestartRequest struct {
	Level     string `json:"level"`
	Holder    string `json:"holder"`
	RequestID string `json:"request_id"`
}

func (request robotRestartRequest) valid() bool {
	return (request.Level == "driver" || request.Level == "power") && request.Holder != "" &&
		request.RequestID != "" && len(validation.IsValidLabelValue(request.RequestID)) == 0
}

// restart answers POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-restart:
// the Run that holds the robot asks it to restart its driver (level driver:
// the driver stopped, the arms let sink, the driver started) or also its
// motors (level power: powered off between, as long as the vendor asks).
// The desired power stays as it is. 409 unless the robot's claim names the
// holder, was made by the caller (or the caller is an operator) and its
// station is not marked. The same request_id asked again is
// answered with the request it already is.
func (r ControlRoutes) restart(c *gin.Context) {
	var request robotRestartRequest
	if err := c.ShouldBindJSON(&request); err != nil || !request.valid() {
		r.RespondRefusal(c, refuse.New(http.StatusBadRequest, refuse.InvalidBody,
			"level must be driver or power, holder the claim's holder and request_id a label value of 1 to 63 characters"))
		return
	}
	actor := r.Actor(c)
	r.writeNode(c, "robot restart", func(node *rlarkv1alpha1.Node) (nodeWrite, *refuse.Refusal) {
		return request.restart(node, actor, r.IsOperator(c))
	})
}

// restart is the request on the robot's Node, or why the actor may not make it.
func (request robotRestartRequest) restart(node *rlarkv1alpha1.Node, actor string, operator bool) (nodeWrite, *refuse.Refusal) {
	if refused := marked(node); refused != nil {
		return nodeWrite{}, refused
	}
	claim := robotClaimOf(node)
	holds := claim != nil && claim.Holder == request.Holder && (claim.By == actor || operator)
	if !holds {
		return nodeWrite{}, busy("the robot is not held by "+request.Holder+" for "+actor, map[string]any{"current": claim})
	}
	var previous RobotRestart
	_ = json.Unmarshal([]byte(node.Annotations[RobotRestartAnnotation]), &previous)
	if previous.ID == request.RequestID && previous.Holder == request.Holder {
		return nodeWrite{reply: previous}, nil
	}
	restart := RobotRestart{
		ID: request.RequestID, Level: request.Level, Holder: request.Holder, By: actor, At: time.Now().UTC().Truncate(time.Second),
	}
	record, _ := json.Marshal(restart)
	return nodeWrite{metadata: map[string]any{"annotations": map[string]string{RobotRestartAnnotation: string(record)}},
		reply: restart, audit: []any{"holder", restart.Holder, "level", restart.Level, "id", restart.ID}}, nil
}

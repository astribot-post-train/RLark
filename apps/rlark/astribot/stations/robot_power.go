package stations

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

const powerTimeout = 10 * time.Second

const robotPowerRefused = "a robot's desired power (label " + stationv1alpha1.RobotPowerLabel + ") is set with PUT /api/v1/rlinf.io/v1alpha1/robots/power"

// unpowerable says why a robot's desired power may not be set. It is a label its power service applies once it runs,
// so a robot just taken over, whose service has not reported on its new Node yet, takes one as well.
func unpowerable(node *rlarkv1alpha1.Node) *refuse.Refusal {
	if node.Labels[stationv1alpha1.RobotModelLabel] != "" && !stationv1alpha1.VendorHolds(node.Labels) {
		return nil
	}
	return undriven(node)
}

// setPower answers PUT /api/v1/rlinf.io/v1alpha1/robots/power: the one way robots' desired power is set. It writes each
// Node's label, with the time the request came so that the same state set again is a new value, and who set it; every
// robot is in the audit log with the actor. The Node's own PATCH and PUT refuse the label, so that no change of it goes
// unrecorded. What was asked is written even if the caller goes away meanwhile.
func (r RobotRoutes) setPower(c *gin.Context) {
	received := time.Now().UTC()
	var request struct {
		Desired string     `json:"desired"`
		Robots  []robotRef `json:"robots" binding:"required,dive"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || !stationv1alpha1.IsRobotPower(request.Desired) {
		r.RespondRefusal(c, refuse.Malformed("desired must be off, powered or ready, and robots a list of {namespace, name}"))
		return
	}
	caller, ok := r.caller(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), powerTimeout)
	defer cancel()
	c.JSON(http.StatusOK, batch(request.Robots, func(robot robotRef) robotOutcome {
		outcome, was := r.setRobotPower(ctx, caller, robot, request.Desired, received)
		log.FromContext(ctx).WithName("audit").Info("robot power", "action", "set", "actor", caller.actor,
			"namespace", robot.Namespace, "node", robot.Name, "desired", request.Desired, "was", was,
			"status", outcome.Status, "reason", outcome.Reason)
		return outcome
	}))
}

// setRobotPower writes the label on the version of the Node it judged, so that a request that came earlier but is
// written late is refused and does not undo a later one. The robot's own reports are written to the same Node: a
// conflict is judged anew until ctx ends. was is the label it found.
func (r RobotRoutes) setRobotPower(
	ctx context.Context, caller robotCaller, robot robotRef, desired string, received time.Time,
) (outcome robotOutcome, was string) {
	_, err := r.writeJudged(ctx, robot.Namespace, robot.Name, math.MaxInt, func(node *rlarkv1alpha1.Node, err error) (map[string]any, error) {
		refused := caller.refused(node, err)
		if refused == nil {
			refused = unpowerable(node)
		}
		if refused != nil {
			return nil, refused
		}
		was = node.Labels[stationv1alpha1.RobotPowerLabel]
		_, at, _ := strings.Cut(was, ".")
		if set, _ := strconv.ParseInt(at, 10, 64); set > received.UnixMilli() {
			return nil, refuse.Conflict("superseded")
		}
		press := stationv1alpha1.NewRobotPowerRequest(desired, caller.actor, received)
		return map[string]any{
			"labels":      map[string]string{stationv1alpha1.RobotPowerLabel: press.Label},
			"annotations": map[string]string{stationv1alpha1.RobotPowerSetAnnotation: press.Record},
		}, nil
	})
	if err != nil {
		return refusedOutcome(kubeFailure(err)), was
	}
	return robotOutcome{Status: http.StatusOK}, was
}

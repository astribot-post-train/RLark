package stations

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The names a robot's power goes by, as station-controller reads and writes them too.
const (
	RobotPowerStateLabel    = stationv1alpha1.RobotPowerStateLabel
	RobotPowerLabel         = stationv1alpha1.RobotPowerLabel
	RobotPowerSetAnnotation = stationv1alpha1.RobotPowerSetAnnotation
)

const powerTimeout = 10 * time.Second

const robotPowerRefused = "a robot's desired power (label " + RobotPowerLabel + ") is set with PUT /api/v1/rlinf.io/v1alpha1/robots/power"

// unpowerable says why a robot's desired power may not be set. It is a label its power service applies once it runs,
// so a robot just taken over, whose service has not reported on its new Node yet, takes one as well.
func unpowerable(node *rlarkv1alpha1.Node) *refuse.Refusal {
	if node.Labels[stationv1alpha1.RobotModelLabel] != "" && node.Labels[RobotHolderLabel] != RobotHeldVendor {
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
		Desired string     `json:"desired" binding:"oneof=off powered ready"`
		Robots  []robotRef `json:"robots" binding:"required,dive"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		r.RespondRefusal(c, refuse.New(http.StatusBadRequest, refuse.InvalidBody,
			"desired must be off, powered or ready, and robots a list of {namespace, name}"))
		return
	}
	allows, ok := r.TenantScope(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), powerTimeout)
	defer cancel()
	actor := r.Actor(c)
	c.JSON(http.StatusOK, batch(request.Robots, func(robot robotRef) robotOutcome {
		outcome, was := r.setRobotPower(ctx, robot, allows, request.Desired, actor, received)
		log.FromContext(ctx).WithName("audit").Info("robot power", "action", "set", "actor", actor,
			"namespace", robot.Namespace, "node", robot.Name, "desired", request.Desired, "was", was, "status", outcome.Status, "reason", outcome.Reason)
		return outcome
	}))
}

// setRobotPower writes the label on the version of the Node it judged, so that a request that came earlier but is
// written late is refused and does not undo a later one. was is the label it found.
func (r RobotRoutes) setRobotPower(ctx context.Context, robot robotRef, allows func(metav1.Object) bool, desired, actor string, received time.Time) (outcome robotOutcome, was string) {
	for { // the robot's own reports are written to the same Node: a conflict is judged anew until ctx ends
		node, refused := r.robotNode(ctx, robot, allows)
		if refused == nil {
			refused = unpowerable(node)
		}
		if refused != nil {
			return refusedOutcome(refused), was
		}
		was = node.Labels[RobotPowerLabel]
		_, at, _ := strings.Cut(was, ".")
		if set, _ := strconv.ParseInt(at, 10, 64); set > received.UnixMilli() {
			return robotOutcome{http.StatusConflict, "superseded"}, was
		}
		press := stationv1alpha1.NewRobotPowerRequest(desired, actor, received)
		_, err := r.PatchNode(ctx, robot.Namespace, robot.Name, patchAt(node.ResourceVersion, map[string]any{
			"labels":      map[string]string{RobotPowerLabel: press.Label},
			"annotations": map[string]string{RobotPowerSetAnnotation: press.Record},
		}))
		if err == nil {
			return robotOutcome{Status: http.StatusOK}, was
		}
		if !apierrors.IsConflict(err) {
			return refusedOutcome(kubeFailure(err)), was
		}
	}
}

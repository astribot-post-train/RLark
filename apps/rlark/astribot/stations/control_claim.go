package stations

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	// RobotClaimLabel is, on a robot's management Node, the Run that holds
	// the robot now. The agents carry it to the cluster's Node, where the
	// robot's model Addon puts it on the host for whatever drives the robot.
	RobotClaimLabel = "rlark.io/robot-claim"
	// RobotClaimSetAnnotation is the whole claim beside it: holder, job, by,
	// grantedAt, until. Only the management plane reads it: a claim ends here,
	// and a robot cut off from the management plane keeps the holder it has.
	RobotClaimSetAnnotation = "rlark.io/robot-claim-set"

	robotClaimRefused = "a robot's claim (label " + RobotClaimLabel + ") is set with PUT and DELETE /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-claim"
)

type RobotClaim struct {
	Holder    string    `json:"holder"`
	Job       string    `json:"job"`
	By        string    `json:"by"`
	GrantedAt time.Time `json:"grantedAt"`
	Until     time.Time `json:"until"`
}

type claimRobotRequest struct {
	Holder       string `json:"holder"`
	Job          string `json:"job"`
	LeaseSeconds int    `json:"leaseSeconds"`
}

func (request claimRobotRequest) valid() bool {
	return request.Holder != "" && len(request.Holder) <= 40 && len(validation.IsValidLabelValue(request.Holder)) == 0 &&
		len(request.Job) <= 253 && request.LeaseSeconds >= 5 && request.LeaseSeconds <= 600
}

// robotClaimOf reads a Node's claim (over or not); nil when it has none.
func robotClaimOf(node metav1.Object) *RobotClaim {
	var claim RobotClaim
	if node.GetLabels()[RobotClaimLabel] != "" {
		_ = json.Unmarshal([]byte(node.GetAnnotations()[RobotClaimSetAnnotation]), &claim)
	}
	if claim.Holder == "" {
		return nil
	}
	return &claim
}

// busy refuses what the robot's holder, or its station's mark, does not leave to the caller; details say which.
func busy(message string, details map[string]any) *refuse.Refusal {
	return &refuse.Refusal{Status: http.StatusConflict, Code: refuse.RobotClaimBusy, Message: message, Details: details}
}

// held refuses what the claim keeps for its holder.
func (claim *RobotClaim) held() *refuse.Refusal {
	return busy("the robot is held by "+claim.Holder, map[string]any{"current": claim})
}

// robotClaimMetadata is the patch metadata that puts the claim (nil: none) on a Node.
func robotClaimMetadata(claim *RobotClaim) map[string]any {
	var label, record any
	if claim != nil {
		text, _ := json.Marshal(claim)
		label, record = claim.Holder, string(text)
	}
	return map[string]any{
		"labels":      map[string]any{RobotClaimLabel: label},
		"annotations": map[string]any{RobotClaimSetAnnotation: record},
	}
}

// claim answers PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-claim: it grants a free robot for the lease, or the
// holder another lease. A claim over its lease is still the robot's until the sweeper ends it. With ?renew=true a free
// robot is not granted: 409 with details.current null.
func (r ControlRoutes) claim(c *gin.Context) {
	request := claimRobotRequest{LeaseSeconds: 60}
	if err := c.ShouldBindJSON(&request); err != nil || !request.valid() {
		r.fail(c, refuse.New(http.StatusBadRequest, refuse.InvalidBody,
			"holder must be a label value of 1 to 40 characters, job at most 253 and leaseSeconds 5 to 600"))
		return
	}
	renew, err := strconv.ParseBool(c.DefaultQuery("renew", "false"))
	if err != nil {
		r.fail(c, refuse.Invalid("renew must be a boolean"))
		return
	}
	actor := r.Actor(c)
	r.writeNode(c, "robot claim", func(node *rlarkv1alpha1.Node) (nodeWrite, *refuse.Refusal) {
		return request.claim(node, actor, renew, time.Now().UTC().Truncate(time.Second))
	})
}

// claim is the robot's next claim, or why the actor does not get one.
func (request claimRobotRequest) claim(node *rlarkv1alpha1.Node, actor string, renewOnly bool, now time.Time) (nodeWrite, *refuse.Refusal) {
	if refused := marked(node); refused != nil {
		refused.Details["current"] = nil
		return nodeWrite{}, refused
	}
	current := robotClaimOf(node)
	ours := current != nil && current.Holder == request.Holder && current.By == actor
	if current != nil && !ours {
		return nodeWrite{}, current.held()
	}
	if renewOnly && !ours {
		return nodeWrite{}, busy("the robot is held by nobody", map[string]any{"current": nil})
	}
	lease := time.Duration(request.LeaseSeconds) * time.Second
	next := RobotClaim{Holder: request.Holder, Job: request.Job, By: actor, GrantedAt: now, Until: now.Add(lease)}
	if ours {
		next.GrantedAt = current.GrantedAt
		next.Job = cmp.Or(next.Job, current.Job) // a renewal that names no Job keeps the claim's
	}
	return nodeWrite{metadata: robotClaimMetadata(&next), reply: next,
		audit: []any{"action", "claim", "holder", next.Holder, "job", next.Job, "until", next.Until, "renewed", ours}}, nil
}

// release answers DELETE /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-claim: the holder gives the robot back (?holder=),
// or an administrator or operator takes it from whoever holds it (?force=true&reason=). The answer is the claim it ended,
// {} when the robot had none.
func (r ControlRoutes) release(c *gin.Context) {
	force, reason, actor := c.Query("force") == "true", c.Query("reason"), r.Actor(c)
	if force && !r.IsOperator(c) {
		r.fail(c, refuse.New(http.StatusForbidden, "", "administrator or operator access required"))
		return
	}
	if force && reason == "" {
		r.fail(c, refuse.Invalid("a forced release needs a reason"))
		return
	}
	r.writeNode(c, "robot claim", func(node *rlarkv1alpha1.Node) (nodeWrite, *refuse.Refusal) {
		current := robotClaimOf(node)
		if current == nil {
			return nodeWrite{reply: gin.H{}}, nil // nothing was held
		}
		ours := current.Holder == c.Query("holder") && current.By == actor
		if !ours && !force {
			return nodeWrite{}, current.held()
		}
		return nodeWrite{metadata: robotClaimMetadata(nil), reply: current, audit: []any{"action", "release",
			"holder", current.Holder, "by", current.By, "job", current.Job, "forced", force, "reason", reason}}, nil
	})
}

// SweepClaims ends the claims whose lease is over, every 10 s. It first leaves the holders a minute to renew when the
// Gateway starts and when its upstream answers again: after an outage longer than a lease every claim is over, and the
// whole site would be let go at once.
func (r ControlRoutes) SweepClaims(ctx context.Context) {
	wait, outage := time.Minute, false
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		claimed, err := r.ListNodes(ctx, metav1.NamespaceAll, metav1.ListOptions{LabelSelector: RobotClaimLabel})
		switch {
		case err != nil:
			log.FromContext(ctx).Error(err, "robot claims are not listed")
			wait, outage = time.Minute, true
		case outage:
			wait, outage = time.Minute, false
		default:
			r.ExpireClaims(ctx, claimed.Items)
			wait = 10 * time.Second
		}
	}
}

// ExpireClaims ends the claims, on the claimed Nodes, whose lease is over. A claim ends on the management plane only:
// the robot does not count the lease.
func (r ControlRoutes) ExpireClaims(ctx context.Context, claimed []rlarkv1alpha1.Node) {
	for i := range claimed {
		node := &claimed[i]
		claim := cmp.Or(robotClaimOf(node), &RobotClaim{}) // a record that cannot be read is over
		if time.Now().Before(claim.Until) {
			continue
		}
		_, err := r.PatchNode(ctx, node.Namespace, node.Name, patchAt(node.ResourceVersion, robotClaimMetadata(nil)))
		log.FromContext(ctx).WithName("audit").Info("robot claim", "action", "expire",
			"namespace", node.Namespace, "node", node.Name, "holder", claim.Holder, "by", claim.By, "job", claim.Job,
			"until", claim.Until, "set", err == nil)
	}
}

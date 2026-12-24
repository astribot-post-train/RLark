package gateway

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// handleSetRobotHolder answers PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-holder:
// who is to hold a robot, its vendor's software or RLark. It is written on the
// robot's Machine, where station-controller acts on it: a takeover waits for
// the vendor's software to let go and joins the robot as a full node, a return
// takes the node out of its cluster and leaves its components stopped on the
// robot. Neither touches the robot's motors or restarts it: it is wanted as it
// is found. A return with offline is for a robot that does not answer: it
// leaves its cluster and is its vendor's at once, and what a return does on the
// robot is done by itself once it answers again. The call is in the audit log.
func (g *Gateway) handleSetRobotHolder(c *gin.Context) {
	var request robotHolderRequest
	err := c.ShouldBindJSON(&request)
	if err != nil || !slices.Contains([]string{stations.RobotHeldVendor, stations.RobotHeldRLark}, request.Holder) {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "holder must be vendor or rlark")
		return
	}
	if request.Offline && request.Holder != stations.RobotHeldVendor {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "only a return is offline")
		return
	}
	ctx, name, namespace := c.Request.Context(), c.Param("name"), c.Query("namespace")
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return
	}
	machine, refused := g.joinedMachine(ctx, name, namespace)
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	if machine == nil {
		respondErrorFull(c, http.StatusNotFound, CodeResourceNotFound, "NoMachine", "no robot joined from the list of machines is this node", nil)
		return
	}
	asked, refused := g.askRobotHolder(ctx, machine, namespace, request, c.GetString(authSubjectKey))
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	status := http.StatusOK
	if asked {
		status = http.StatusAccepted
	}
	c.JSON(status, gin.H{"holder": request.Holder})
}

type robotHolderRequest struct {
	Holder  string `json:"holder"`
	Offline bool   `json:"offline"`
}

// joinedMachine is the Machine joined as the node name of the namespace's cluster, nil when there is none.
func (g *Gateway) joinedMachine(ctx context.Context, name, namespace string) (*stationv1alpha1.Machine, *refusal) {
	machines, err := g.machines().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, refuseUnavailable("Machine request failed")
	}
	for i := range machines.Items {
		machine, err := typedobject.Decode[stationv1alpha1.Machine](&machines.Items[i])
		if err != nil || machine.Status.NodeName != name || machine.Status.ClusterID == "" {
			continue
		}
		agent, refused := g.agentNamespace(ctx, machine.Status.ClusterID)
		if refused != nil {
			return nil, refused
		}
		if agent == namespace {
			return &machine, nil
		}
	}
	return nil, nil
}

// robotHolder is who holds the robot, and whether its last change of hands stopped; refused while one is under way or
// when nobody ever held it. A Machine without an admission (its change of hands was withdrawn, or it joined before
// robots could change hands) is held as its NodeAdmission says, as station-controller reads it too.
func (g *Gateway) robotHolder(
	ctx context.Context, machine *stationv1alpha1.Machine, namespace string,
) (holder string, stopped bool, refused *refusal) {
	stopped = machine.Status.Problem != ""
	holder = ptr.Deref(machine.Spec.Admit, stationv1alpha1.MachineAdmit{}).Holder
	discovered := machine.Status.Phase == stationv1alpha1.MachineDiscovered
	if holder == "" && !discovered {
		admission, err := typedobject.Get[stationv1alpha1.NodeAdmission](ctx, g.nodeAdmissions(namespace), machine.Status.NodeName)
		if err != nil && !apierrors.IsNotFound(err) {
			return "", false, refuseUnavailable("NodeAdmission request failed")
		}
		holder = admission.Spec.Labels[stations.RobotHolderLabel]
	}
	switch {
	case machine.Status.Phase == stationv1alpha1.MachineAdmitted && !stopped:
		return "", false, refuseConflictFor("ChangingHands", "the robot is changing hands already")
	case holder == "" || discovered:
		return "", false, refuseConflictFor("NoHolder", "the robot did not join held by its vendor or by RLark")
	}
	return holder, stopped, nil
}

// askRobotHolder writes on the Machine who is to hold the robot; asked is false when that is who holds it already.
func (g *Gateway) askRobotHolder(
	ctx context.Context, machine *stationv1alpha1.Machine, namespace string, request robotHolderRequest, actor string,
) (asked bool, refused *refusal) {
	decision, err := changeMachineSpec(ctx, g.machines(), machine, func(machine *stationv1alpha1.Machine) machineDecision[string] {
		holder, stopped, refused := g.robotHolder(ctx, machine, namespace)
		if refused != nil || holder == request.Holder && !stopped {
			return machineDecision[string]{refused: refused}
		}
		return machineDecision[string]{found: holder, change: map[string]any{"admit": map[string]any{
			// Without an admission, the cluster the robot is to change hands in is the one it joined.
			"clusterID": cmp.Or(ptr.Deref(machine.Spec.Admit, stationv1alpha1.MachineAdmit{}).ClusterID, machine.Status.ClusterID),
			"holder":    request.Holder, "offline": request.Offline,
			"requestedBy": actor, "requestedAt": time.Now().UTC().Format(time.RFC3339),
		}}}
	})
	if decision.refused != nil || decision.change == nil {
		return false, decision.refused
	}
	log.FromContext(ctx).WithName("audit").Info("robot holder", "action", "set", "actor", actor, "namespace", namespace,
		"node", decision.machine.Status.NodeName, "was", decision.found, "now", request.Holder, "offline", request.Offline, "set", err == nil)
	if apierrors.IsConflict(err) {
		return false, refuseConflictFor("ChangedMeanwhile", "the robot changed meanwhile; try again")
	}
	if err != nil {
		return false, refuseUnavailable("Machine request failed")
	}
	return true, nil
}

package gateway

import (
	"cmp"
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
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
	if err := c.ShouldBindJSON(&request); err != nil || request.Holder != stations.RobotHeldVendor && request.Holder != stations.RobotHeldRLark {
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
	machine, ok := g.joinedMachine(c, name, namespace)
	if !ok {
		return
	}
	if machine == nil {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "no robot joined from the list of machines is this node")
		return
	}
	actor := c.GetString(authSubjectKey)
	for retried := false; ; retried = true {
		holder, stopped, refused := g.robotHolder(ctx, machine, namespace, name)
		if refused != nil {
			respondRefusal(c, refused)
			return
		}
		if holder == request.Holder && !stopped {
			c.JSON(http.StatusOK, gin.H{"holder": holder})
			return
		}
		latest, err := g.askRobotHolder(ctx, machine, request, actor)
		if latest != nil && !retried {
			machine = latest
			continue
		}
		log.FromContext(ctx).WithName("audit").Info("robot holder", "action", "set", "actor", actor, "namespace", namespace, "node", name, "was", holder, "now", request.Holder, "offline", request.Offline, "set", err == nil)
		switch {
		case apierrors.IsConflict(err):
			respondError(c, http.StatusConflict, CodeResourceConflict, "the robot changed meanwhile; try again")
		case err != nil:
			respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Machine request failed")
		default:
			c.JSON(http.StatusAccepted, gin.H{"holder": request.Holder})
		}
		return
	}
}

type robotHolderRequest struct {
	Holder  string `json:"holder"`
	Offline bool   `json:"offline"`
}

// joinedMachine is the Machine joined as the node name of the namespace's cluster, nil when there is none. On failure
// it has answered.
func (g *Gateway) joinedMachine(c *gin.Context, name, namespace string) (*unstructured.Unstructured, bool) {
	machines, err := g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).List(c.Request.Context(), metav1.ListOptions{})
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Machine request failed")
		return nil, false
	}
	for i := range machines.Items {
		machine, err := fromUnstructured[stationv1alpha1.Machine](&machines.Items[i])
		if err != nil || machine.Status.NodeName != name || machine.Status.ClusterID == "" {
			continue
		}
		agent, err := g.stationNamespace(c, machine.Status.ClusterID)
		if err != nil {
			return nil, false
		}
		if agent == namespace {
			return &machines.Items[i], true
		}
	}
	return nil, true
}

// robotHolder is who holds the robot, and whether its last change of hands stopped; refused while one is under way or
// when nobody ever held it. A Machine without an admission (its change of hands was withdrawn, or it joined before
// robots could change hands) is held as its NodeAdmission says, as station-controller reads it too.
func (g *Gateway) robotHolder(ctx context.Context, machine *unstructured.Unstructured, namespace, name string) (holder string, stopped bool, refused *refusal) {
	joins, err := g.machineJoins(ctx)
	if err != nil {
		return "", false, refuseUnavailable("NodeOperation request failed")
	}
	view := stations.MachineView(machine, joins, nil)
	stopped = view.Problem != ""
	typed, _ := fromUnstructured[stationv1alpha1.Machine](machine)
	holder = ptr.Deref(typed.Spec.Admit, stationv1alpha1.MachineAdmit{}).Holder
	discovered := view.Phase == "Discovered"
	if holder == "" && !discovered {
		admission, err := getTyped[stationv1alpha1.NodeAdmission](ctx, g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace), name)
		if err != nil && !apierrors.IsNotFound(err) {
			return "", false, refuseUnavailable("NodeAdmission request failed")
		}
		holder = admission.Spec.Labels[stations.RobotHolderLabel]
	}
	switch {
	case view.Phase == "Admitted" && !stopped:
		return "", false, refuseConflict("the robot is changing hands already")
	case holder == "" || discovered:
		return "", false, refuseConflict("the robot did not join held by its vendor or by RLark")
	}
	return holder, stopped, nil
}

// askRobotHolder writes on the Machine who is to hold the robot. Discovery sightings and the Machine's reconciler
// write its status all the time, which moves its resourceVersion without touching who asked for what: after such a
// conflict it is also given as it is now, to be judged and asked once more. A spec that changed meanwhile is another
// asker's, and stays a conflict.
func (g *Gateway) askRobotHolder(ctx context.Context, machine *unstructured.Unstructured, request robotHolderRequest, actor string) (latest *unstructured.Unstructured, err error) {
	typed, _ := fromUnstructured[stationv1alpha1.Machine](machine)
	admit := ptr.Deref(typed.Spec.Admit, stationv1alpha1.MachineAdmit{})
	asked := machine.DeepCopy()
	for field, value := range map[string]any{
		// Without an admission, the cluster the robot is to change hands in is the one it joined.
		"clusterID": cmp.Or(admit.ClusterID, typed.Status.ClusterID),
		"holder":    request.Holder, "offline": request.Offline,
		"requestedBy": actor, "requestedAt": time.Now().UTC().Format(time.RFC3339),
	} {
		_ = unstructured.SetNestedField(asked.Object, value, "spec", "admit", field)
	}
	machines := g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace)
	_, err = machines.Update(ctx, asked, metav1.UpdateOptions{})
	if !apierrors.IsConflict(err) {
		return nil, err
	}
	latest, readErr := machines.Get(ctx, machine.GetName(), metav1.GetOptions{})
	if readErr != nil || !apiequality.Semantic.DeepEqual(latest.Object["spec"], machine.Object["spec"]) {
		return nil, err
	}
	return latest, err
}

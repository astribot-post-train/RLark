package gateway

import (
	"cmp"
	"context"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"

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
	var request struct {
		Holder  string `json:"holder"`
		Offline bool   `json:"offline"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Holder != stations.RobotHeldVendor && request.Holder != stations.RobotHeldRLark {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "holder must be vendor or rlark")
		return
	}
	if request.Offline && request.Holder != stations.RobotHeldVendor {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "only a return is offline")
		return
	}
	ctx, name, namespace, actor := c.Request.Context(), c.Param("name"), c.Query("namespace"), c.GetString(authSubjectKey)
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return
	}
	machines := g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace)
	machine, ok := g.joinedMachine(c, machines, name, namespace)
	if !ok {
		return
	}
	// The Machine as first read: a retry goes ahead only while nobody else asked for it meanwhile.
	asked := machine.DeepCopy()
	for retried := false; ; retried = true {
		joins, err := g.machineJoins(ctx)
		if err != nil {
			respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeOperation request failed")
			return
		}
		view := stations.MachineView(machine, joins, nil)
		holder, err := g.robotHolder(ctx, machine, view, namespace, name)
		if err != nil {
			respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeAdmission request failed")
			return
		}
		switch {
		case view.Phase == "Admitted" && view.Problem == "":
			respondErrorFull(c, http.StatusConflict, CodeResourceConflict, "ChangingHands", "the robot is changing hands already", nil)
			return
		case holder == "" || view.Phase == "Discovered":
			respondErrorFull(c, http.StatusConflict, CodeResourceConflict, "NoHolder", "the robot did not join held by its vendor or by RLark", nil)
			return
		case holder == request.Holder && view.Problem == "":
			c.JSON(http.StatusOK, gin.H{"holder": holder})
			return
		}
		now := time.Now().UTC()
		// A robot that joined before it could change hands has no admission on its Machine at all: the cluster it is to
		// change hands in is the one it joined.
		typed, _ := fromUnstructured[stationv1alpha1.Machine](machine)
		admittedCluster := ""
		if typed.Spec.Admit != nil {
			admittedCluster = typed.Spec.Admit.ClusterID
		}
		cluster := cmp.Or(admittedCluster, typed.Status.ClusterID)
		for field, value := range map[string]string{"clusterID": cluster, "holder": request.Holder, "requestedBy": actor, "requestedAt": now.Format(time.RFC3339)} {
			_ = unstructured.SetNestedField(machine.Object, value, "spec", "admit", field)
		}
		_ = unstructured.SetNestedField(machine.Object, request.Offline, "spec", "admit", "offline")
		_, err = machines.Update(ctx, machine, metav1.UpdateOptions{})
		// Discovery sightings and the Machine's reconciler write its status all the time, which moves its
		// resourceVersion without touching who asked for what: read it once more and ask again. A spec that
		// changed meanwhile is another asker's, and stays a conflict.
		if apierrors.IsConflict(err) && !retried {
			if latest, getErr := machines.Get(ctx, asked.GetName(), metav1.GetOptions{}); getErr == nil && apiequality.Semantic.DeepEqual(latest.Object["spec"], asked.Object["spec"]) {
				machine = latest
				continue
			}
		}
		log.FromContext(ctx).WithName("audit").Info("robot holder", "action", "set", "actor", actor, "namespace", namespace, "node", name, "was", holder, "now", request.Holder, "offline", request.Offline, "set", err == nil)
		switch {
		case apierrors.IsConflict(err):
			respondErrorFull(c, http.StatusConflict, CodeResourceConflict, "ChangedMeanwhile", "the robot changed meanwhile; try again", nil)
		case err != nil:
			respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Machine request failed")
		default:
			c.JSON(http.StatusAccepted, gin.H{"holder": request.Holder})
		}
		return
	}
}

// joinedMachine is the Machine joined as the node name of the namespace's cluster. On failure it has answered.
func (g *Gateway) joinedMachine(c *gin.Context, machines dynamic.ResourceInterface, name, namespace string) (*unstructured.Unstructured, bool) {
	list, err := machines.List(c.Request.Context(), metav1.ListOptions{})
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Machine request failed")
		return nil, false
	}
	for i := range list.Items {
		typed, err := fromUnstructured[stationv1alpha1.Machine](&list.Items[i])
		if err == nil && typed.Status.NodeName == name && typed.Status.ClusterID != "" {
			if agent, err := g.stationNamespace(c, typed.Status.ClusterID); err != nil {
				return nil, false
			} else if agent == namespace {
				return &list.Items[i], true
			}
		}
	}
	respondErrorFull(c, http.StatusNotFound, CodeResourceNotFound, "NoMachine", "no robot joined from the list of machines is this node", nil)
	return nil, false
}

// robotHolder is who holds the robot. A robot that joined before it could change hands has no holder on its Machine:
// it is held as its NodeAdmission says, as station-controller reads it too. One whose Machine still names a join that
// stopped reads Admitted with a problem and is held the same way.
func (g *Gateway) robotHolder(ctx context.Context, machine *unstructured.Unstructured, view stations.Machine, namespace, name string) (string, error) {
	typed, _ := fromUnstructured[stationv1alpha1.Machine](machine)
	holder := ""
	if typed.Spec.Admit != nil {
		holder = typed.Spec.Admit.Holder
	}
	if holder != "" || view.Phase == "Discovered" {
		return holder, nil
	}
	admission, err := getTyped[stationv1alpha1.NodeAdmission](ctx, g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace), name)
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return admission.Spec.Labels[stations.RobotHolderLabel], nil
}

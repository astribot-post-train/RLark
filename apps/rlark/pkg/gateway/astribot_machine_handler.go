package gateway

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/machinerequest"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// machineNamespace is where the Machines are: with the SiteNetwork.
const machineNamespace = identity.StationNamespace

func (g *Gateway) machineRequests() machinerequest.Service {
	return machinerequest.Service{
		Machines: g.machines(), NodeClasses: g.nodeClasses(), RobotModels: g.stationClient.Resource(stations.RobotModelsResource),
		Operations: g.nodeOperations, Admissions: g.nodeAdmissions, NodeJoins: g.kubeClient.RlinfV1alpha1().NodeJoins(),
		AgentNamespace: g.agentNamespace,
	}
}

// handleRejoinMachine answers POST /api/v1/station/machines/:name/rejoin with the rejoin's NodeOperation.
func (g *Gateway) handleRejoinMachine(c *gin.Context) {
	var request machinerequest.RejoinRequest
	if !decodeOneJSON(c, maxNodeOperationRequestBytes, &request, false) {
		return
	}
	operation, refused := g.machineRequests().Rejoin(c.Request.Context(), c.Param("name"), request, c.GetString(authSubjectKey))
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	c.Header("Location", nodeOperationPath(operation.GetName(), request.ClusterID))
	c.JSON(http.StatusAccepted, gin.H{"data": safeNodeOperation(operation)})
}

// handleForgetMachine answers DELETE /api/v1/station/machines/:name.
func (g *Gateway) handleForgetMachine(c *gin.Context) {
	respondMachineChanged(c, g.machineRequests().Forget)
}

// handleWithdrawMachineJoin answers POST /api/v1/station/machines/:name/withdraw.
func (g *Gateway) handleWithdrawMachineJoin(c *gin.Context) {
	respondMachineChanged(c, g.machineRequests().Withdraw)
}

func respondMachineChanged(c *gin.Context, change func(ctx context.Context, name, actor string) *refuse.Refusal) {
	name := c.Param("name")
	if refused := change(c.Request.Context(), name, c.GetString(authSubjectKey)); refused != nil {
		respondRefusal(c, refused)
		return
	}
	c.JSON(http.StatusOK, gin.H{"name": name})
}

// handleListMachines answers GET /api/v1/station/machines?site=&phase=: the
// machines RLark knows of, newest sighting first, and their classes.
func (g *Gateway) handleListMachines(c *gin.Context) {
	ctx := c.Request.Context()
	list, err := g.machines().List(ctx, metav1.ListOptions{})
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "Machine request failed")
		return
	}
	typedClasses, err := typedobject.List[stationv1alpha1.NodeClass](ctx, g.nodeClasses(), metav1.ListOptions{})
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass request failed")
		return
	}
	classes := map[string]stations.MachineClass{}
	for i := range typedClasses {
		nc := &typedClasses[i]
		class := machineClass(nc)
		if class.Access, err = g.nodeClassAccessOf(ctx, nc); err != nil {
			respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass access status request failed")
			return
		}
		classes[nc.Name] = class
	}
	joins, err := g.machineRequests().Joins(ctx)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeOperation request failed")
		return
	}
	site, phase := c.Query("site"), c.Query("phase")
	items := make([]stations.Machine, 0, len(list.Items))
	for i := range list.Items {
		view := stations.MachineView(&list.Items[i], joins, classes)
		if (site == "" || view.Site == site) && (phase == "" || view.Phase == phase) {
			items = append(items, view)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].LastSeen > items[j].LastSeen })
	c.JSON(http.StatusOK, gin.H{"items": items, "classes": classes})
}

// machineClass is what the list shows of a NodeClass, without its passwords.
func machineClass(nc *stationv1alpha1.NodeClass) stations.MachineClass {
	kind, model := nc.Identity()
	class := stations.MachineClass{
		Kind: string(kind), Model: nc.Spec.Model, RobotModel: model,
		Labels: nc.Spec.Labels, Taints: nc.Spec.Taints, HasDiscovery: nc.Spec.Discovery != nil,
	}
	if nc.Spec.Discovery != nil {
		class.HostKeyFingerprints = nc.Spec.Discovery.HostKeyFingerprints
	}
	if nc.Spec.Naming != nil {
		class.Naming, _ = runtime.DefaultUnstructuredConverter.ToUnstructured(nc.Spec.Naming)
	}
	return class
}

// handleAdmitMachines answers POST /api/v1/station/machines/admit: the
// administrator's decision that the named machines are to be nodes of a
// cluster. It is written on each Machine (spec.admit) with who and when;
// station-controller names, admits and joins them. Each machine is answered
// for by itself: one that cannot be admitted does not hold the others back.
func (g *Gateway) handleAdmitMachines(c *gin.Context) {
	var request stations.MachineAdmissionRequest
	if !decodeOneJSON(c, maxNodeOperationRequestBytes, &request, false) {
		return
	}
	if err := request.Validate(); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	}
	ctx := c.Request.Context()
	// The cluster is a registered one; where its machines reach its API, Station API answers them.
	if _, err := g.stationNamespace(c, request.ClusterID); err != nil {
		return
	}
	joins, err := g.machineRequests().Joins(ctx)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeOperation request failed")
		return
	}
	answers := stations.AdmitMachines(ctx, request, joins,
		g.machines(), g.nodeClasses(), g.stationClient.Resource(stations.RobotModelsResource),
		c.GetString(authSubjectKey), time.Now())
	c.JSON(http.StatusOK, gin.H{"machines": answers})
}

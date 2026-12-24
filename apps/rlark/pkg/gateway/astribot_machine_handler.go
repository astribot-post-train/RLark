package gateway

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/machinerequest"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

// machineNamespace is where the Machines are: with the SiteNetwork.
const machineNamespace = identity.StationNamespace

func (g *Gateway) machineRequests() machinerequest.Service {
	return machinerequest.Service{
		Machines: g.machines(), NodeClasses: g.nodeClasses(), RobotModels: g.stationClient.Resource(stations.RobotModelsResource),
		Operations: g.nodeOperations, Admissions: g.nodeAdmissions, Enrollments: g.enrollments, Nodes: g.rlarkNodes,
		NodeJoins: g.kubeClient.RlinfV1alpha1().NodeJoins(), AgentNamespace: g.agentNamespace,
	}
}

// handleRejoinMachine answers POST /api/v1/station/machines/:name/rejoin with the rejoin's NodeOperation.
func (g *Gateway) handleRejoinMachine(c *gin.Context) {
	var request machinerequest.RejoinRequest
	if !decodeOneJSON(c, maxNodeOperationRequestBytes, &request, false) {
		return
	}
	operation, refused := g.machineRequests().Rejoin(c.Request.Context(), c.Param("name"), request, actorOf(c))
	if answerRefusal(c, refused) {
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
	respondResult(c, gin.H{"name": name}, change(c.Request.Context(), name, actorOf(c)))
}

// handleListMachines answers GET /api/v1/station/machines?site=&phase=, newest sighting first, with the classes.
func (g *Gateway) handleListMachines(c *gin.Context) {
	listing, refused := g.machineRequests().List(c.Request.Context(), g.classAccess(), c.Query("site"), c.Query("phase"))
	respondResult(c, listing, refused)
}

// handleAdmitMachines answers POST /api/v1/station/machines/admit: it writes on each Machine (spec.admit) that it is to
// be a node of the cluster, and station-controller names, admits and joins it. Each machine is answered for by itself:
// one that cannot be admitted does not hold the others back.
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
		respondUnavailable(c, refuse.OperationRequestFailed)
		return
	}
	answers := stations.AdmitMachines(ctx, request, joins, g.machines(), g.nodeClasses(), actorOf(c), time.Now())
	c.JSON(http.StatusOK, gin.H{"machines": answers})
}

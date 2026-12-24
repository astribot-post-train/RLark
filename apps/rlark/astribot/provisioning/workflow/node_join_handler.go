package workflow

import (
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// nodeJoinClusterLabel holds a NodeJoin's cluster, by which a cluster's joins are listed.
const nodeJoinClusterLabel = "rlark.io/cluster"

type createNodeJoinRequest struct {
	ClusterID        string            `json:"cluster_id"`
	MachineName      string            `json:"machine_name,omitempty"`
	HostKey          string            `json:"host_key,omitempty"`
	HostKeyAlgorithm string            `json:"host_key_algorithm,omitempty"`
	MachineType      string            `json:"machine_type,omitempty"`
	MachineModel     string            `json:"machine_model,omitempty"`
	Labels           map[string]string `json:"labels,omitempty"`
	// The machine's SSH port is 22 when it is not given.
	rlarkv1alpha1.SSHMachine
	Password     string `json:"password"`
	SudoPassword string `json:"sudo_password,omitempty"`
	// NodeName is the node's name; empty takes the machine's host name.
	NodeName string `json:"node_name,omitempty"`
	// TunnelEndpoint is the ip:port other sites dial for the machine's tunnel, when it joins through one; empty, the
	// address at port 51820, which must then be an IPv4 address.
	TunnelEndpoint string `json:"tunnel_endpoint,omitempty"`
}

// nodeJoinRequest retries a join from the stage it stopped at, or clears it. User, when given, is the account to log
// in with from now on; MachineGone (clear) says the machine is not there to be put back.
type nodeJoinRequest struct {
	Password     string `json:"password"`
	SudoPassword string `json:"sudo_password,omitempty"`
	User         string `json:"user"`
	MachineGone  bool   `json:"machine_gone"`
}

// HandleCreateNodeJoin answers POST /api/v1/station/node-joins: it logs in to the machine once, at once, so that a
// password the machine refuses is said on the form and the node's name is known; then it records the join and runs
// its stages in the background, from the login it made.
func (g *Service) HandleCreateNodeJoin(c *gin.Context) {
	var request createNodeJoinRequest
	if !g.http.DecodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	request.TunnelEndpoint = strings.TrimSpace(request.TunnelEndpoint)
	if problem := nodeJoinRequestProblem(request); problem != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": problem})
		return
	}
	namespace, err := g.http.StationNamespace(c, request.ClusterID)
	if err != nil {
		return
	}
	j, err := g.createNodeJoin(c.Request.Context(), request, g.http.Actor(c), namespace)
	if err != nil {
		g.respondJoinError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{"data": j})
}

// nodeJoinRequestProblem says what of a join request is invalid, if anything.
func nodeJoinRequestProblem(request createNodeJoinRequest) string {
	switch {
	case request.ClusterID == "":
		return "cluster_id is required"
	case net.ParseIP(request.Address) == nil && len(validation.IsDNS1123Subdomain(request.Address)) > 0:
		return "address must be an IP address or host name"
	case request.Port < 0 || request.Port > 65535:
		return "port must be 1-65535"
	case request.User == "" || len(request.User) > 64 || strings.ContainsAny(request.User, " \t\r\n\x00'\"\\$`"):
		return "user is required: at most 64 characters, without blanks, quotes, \\, $ or `"
	case request.Password == "" || len(request.Password) > 4096 || len(request.SudoPassword) > 4096:
		return "password is required, and a password is at most 4096 bytes"
	case request.TunnelEndpoint != "" && !provisioning.ValidTunnelEndpoint(request.TunnelEndpoint):
		return "tunnel_endpoint must be an IPv4 ip:port"
	case request.MachineType != "" && request.MachineType != string(stationv1alpha1.MachineCategoryServer):
		return "NodeJoin only accepts Server machines"
	}
	for key, value := range request.Labels {
		if len(validation.IsQualifiedName(key)) > 0 || len(validation.IsValidLabelValue(value)) > 0 {
			return "labels must be valid Kubernetes labels"
		}
	}
	return ""
}

// HandleListNodeJoins answers GET /api/v1/station/node-joins?cluster_id=: the cluster's joins, running ones first,
// then the newest.
func (g *Service) HandleListNodeJoins(c *gin.Context) {
	clusterID := c.Query("cluster_id")
	if clusterID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cluster_id is required"})
		return
	}
	items, err := NodeJoinsOf(c.Request.Context(), g.kubeClient, clusterID)
	if err != nil {
		g.http.RespondKubeError(c, "list node joins: "+err.Error(), err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items})
}

func (g *Service) nodeJoinOf(c *gin.Context) (*rlarkv1alpha1.NodeJoin, bool) {
	return readNamed(g, c, "node join", g.kubeClient.RlinfV1alpha1().NodeJoins().Get)
}

func (g *Service) HandleGetNodeJoin(c *gin.Context) {
	j, found := g.nodeJoinOf(c)
	if !found {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": j})
}

// HandleRetryNodeJoin answers POST /api/v1/station/node-joins/:name/retry: a join that stopped goes on from its stage.
func (g *Service) HandleRetryNodeJoin(c *gin.Context) {
	var request nodeJoinRequest
	if !g.http.DecodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	j, found := g.nodeJoinOf(c)
	if !found {
		return
	}
	if j.Annotations[nodeJoinCleanupAnnotation] != "" {
		g.http.RespondError(c, http.StatusConflict, Conflict, "the SSH join is being cleared; retry cleanup")
		return
	}
	what := "the join of " + j.Spec.NodeName
	if err := retryRefusal(what, j.Status.Phase, j.Status.Stage, joinStages); err != nil {
		g.respondJoinError(c, err)
		return
	}
	namespace, err := g.http.StationNamespace(c, j.Spec.ClusterID)
	if err != nil {
		return
	}
	run := g.newNodeJoinRun(j.Name, namespace, request.Password, request.SudoPassword)
	j, err = resume(c.Request.Context(), run.stagedRun, what, j.Status.Stage,
		j, &j.Spec.Machine.User, request.User, g.kubeClient.RlinfV1alpha1().NodeJoins().Update)
	if err != nil {
		g.respondJoinError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"data": j})
}

// HandleClearNodeJoin clears owned tunnel state before installation, or
// submits a UID-bound removal for an interrupted installation. Successful
// joins can be removed from history without removing their nodes.
func (g *Service) HandleClearNodeJoin(c *gin.Context) {
	var request nodeJoinRequest
	if !g.http.DecodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, true) {
		return
	}
	j, found := g.nodeJoinOf(c)
	if !found {
		return
	}
	namespace, err := g.http.StationNamespace(c, j.Spec.ClusterID)
	if err != nil {
		return
	}
	clearing, err := g.startJoinClear(j, namespace, g.http.Actor(c), request)
	if err != nil {
		g.respondJoinError(c, err)
		return
	}
	defer g.nodeJoins.end(j.Name)
	defer clearing.discard()
	if err := clearing.takeBack(c.Request.Context()); err != nil {
		c.JSON(clearStoppedStatus(err), gin.H{"error": err.Error(), "steps": clearing.steps})
		return
	}
	c.JSON(http.StatusOK, gin.H{"steps": clearing.steps})
}

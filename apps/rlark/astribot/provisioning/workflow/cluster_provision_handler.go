package workflow

import (
	"cmp"
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// createClusterProvisionRequest is what "new cluster" asks for: the new site, its first machine and how to log in
// to it. The password is used for this making only and kept nowhere.
type createClusterProvisionRequest struct {
	Site string `json:"site"`
	// Type is the new cluster's type, gpu or robot (the Cluster's label rlark.io/cluster-type).
	Type string `json:"type"`
	// Cluster is the new cluster's name; empty, rlark-<site>-<type>.
	Cluster string `json:"cluster"`
	rlarkv1alpha1.SSHMachine
	Password string `json:"password"`
	// NodeName, instead of an address and a login, is the node of a machine that joins by a code
	// (POST /cluster-provisions/:name/code): one RLark reaches over no SSH, as one on the Internet.
	NodeName string `json:"node_name"`
	// TunnelEndpoint is the ip:port other sites dial for the machine's tunnel; empty, the address at port 51820.
	TunnelEndpoint string `json:"tunnel_endpoint"`
}

// fillIn trims what was typed and gives what was left out its default.
func (req *createClusterProvisionRequest) fillIn() {
	for _, field := range []*string{&req.Site, &req.Cluster, &req.Address, &req.User, &req.TunnelEndpoint, &req.NodeName} {
		*field = strings.TrimSpace(*field)
	}
	req.Cluster = cmp.Or(req.Cluster, apis.RLarkAgentNamespacePrefix+req.Site+"-"+req.Type)
	req.Port = cmp.Or(req.Port, 22)
	req.TunnelEndpoint = provisioning.TunnelEndpoint(req.TunnelEndpoint, req.Address)
}

// clusterProvisionRequest retries a making from the stage it stopped at, or clears it. User, when given, is the account
// to log in to the machine with from now on (the one given first was refused); MachineGone (clear) says the machine is
// not there to be put back (reinstalled, returned), and only RLark's own records go.
type clusterProvisionRequest struct {
	Password    string `json:"password"`
	User        string `json:"user"`
	MachineGone bool   `json:"machine_gone"`
}

func (g *Service) HandleListClusterProvisions(c *gin.Context) {
	list, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().List(c.Request.Context(), metav1.ListOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "list cluster provisions: "+err.Error(), err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": list.Items})
}

func (g *Service) provisionOf(c *gin.Context) (*rlarkv1alpha1.ClusterProvision, bool) {
	return readNamed(g, c, "cluster provision", g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get)
}

func (g *Service) HandleGetClusterProvision(c *gin.Context) {
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": p})
}

func (g *Service) HandleCreateClusterProvision(c *gin.Context) {
	var req createClusterProvisionRequest
	if !g.http.BindJSON(c, &req) {
		return
	}
	req.fillIn()
	if problem := clusterProvisionRequestProblem(req); problem != "" {
		g.http.RespondError(c, http.StatusBadRequest, InvalidRequest, problem)
		return
	}
	p, err := g.createProvision(c.Request.Context(), req, g.http.Actor(c))
	if err != nil {
		g.respondProvisionError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": p})
}

// clusterProvisionRequestProblem says what of a new cluster's request is invalid, if anything.
func clusterProvisionRequestProblem(req createClusterProvisionRequest) string {
	switch {
	case !provisioning.ValidClusterType(req.Type):
		return "type must be gpu or robot"
	case len(validation.IsDNS1123Label(req.Site)) > 0:
		return "site must be lower-case letters, digits and -"
	case !strings.HasPrefix(req.Cluster, apis.RLarkAgentNamespacePrefix) || len(validation.IsDNS1123Label(req.Cluster)) > 0:
		return "cluster must start with " + apis.RLarkAgentNamespacePrefix + " and be lower-case letters, digits and -"
	}
	if req.NodeName != "" {
		switch {
		case req.Address != "" || req.User != "" || req.Password != "":
			return "give node_name for a machine that joins by a code, or address, user and password for one RLark logs in to"
		case len(validation.IsDNS1123Label(req.NodeName)) > 0:
			return "node_name must be lower-case letters, digits and -"
		}
		return ""
	}
	switch {
	case net.ParseIP(req.Address) == nil && (req.Address == "" || strings.ContainsAny(req.Address, " /:@")):
		return "address must be the machine's IP address or host name"
	case req.User == "" || req.Password == "":
		return "user and password are required"
	case req.Port < 1 || req.Port > 65535:
		return "port must be 1-65535"
	case !provisioning.ValidTunnelEndpoint(req.TunnelEndpoint):
		return "tunnel_endpoint must be an IPv4 ip:port (the address is a host name: give it)"
	}
	return ""
}

func (g *Service) HandleRetryClusterProvision(c *gin.Context) {
	var req clusterProvisionRequest
	if !g.http.BindJSON(c, &req) {
		return
	}
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	what := "the making of " + p.Name
	err := retryRefusal(what, p.Status.Phase, p.Status.Stage, provisionStages)
	if err != nil {
		g.respondProvisionError(c, err)
		return
	}
	ctx := c.Request.Context()
	if p.Spec.Machine != nil {
		p, err = changeAccount(ctx, p, &p.Spec.Machine.User, req.User, g.kubeClient.RlinfV1alpha1().ClusterProvisions().Update)
		if err != nil {
			g.respondProvisionError(c, err)
			return
		}
	}
	if !g.newProvisionRun(p.Name, req.Password).start(ctx, p.Status.Stage) {
		g.respondProvisionError(c, conflict(what+" is running"))
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": p})
}

// HandleClusterProvisionCode answers POST /api/v1/cluster-provisions/:name/code: a code for the machine that becomes
// the new cluster's control plane, once its site is declared. A new code takes the place of the one before. It is
// answered once, with the line to run on the machine.
func (g *Service) HandleClusterProvisionCode(c *gin.Context) {
	var req nodeadmission.ReissueRequest
	if !g.http.DecodeOneJSON(c, maxNodeAdmissionRequestBytes, &req, true) {
		return
	}
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	issued, err := g.issueProvisionCode(c.Request.Context(), p, g.http.Actor(c), req.TTLSeconds)
	if err != nil {
		g.respondProvisionError(c, err)
		return
	}
	status := http.StatusOK
	if issued.Created {
		status = http.StatusCreated
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, issued)
}

// HandleClearClusterProvision answers POST /api/v1/cluster-provisions/:name/clear: a making that stopped half way,
// or the record of one whose cluster was deleted, is taken away so that the site, the cluster's name and the machine
// can be used again. Until then they are held: the SiteNetwork has the site, the control plane's name and the hub by
// its key, and a new cluster of the name is refused. It answers what it did, a line a step.
func (g *Service) HandleClearClusterProvision(c *gin.Context) {
	var req clusterProvisionRequest
	if !g.http.BindJSON(c, &req) {
		return
	}
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	clearing, err := g.startProvisionClear(c.Request.Context(), p, req)
	if err != nil {
		g.respondProvisionError(c, err)
		return
	}
	defer clearing.end()
	if err := clearing.takeBack(c.Request.Context()); err != nil {
		c.JSON(clearStoppedStatus(err), gin.H{"success": false, "message": err.Error(), "steps": clearing.steps})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "steps": clearing.steps})
}

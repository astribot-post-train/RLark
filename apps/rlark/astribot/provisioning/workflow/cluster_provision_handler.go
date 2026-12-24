package workflow

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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
	Cluster  string `json:"cluster"`
	Address  string `json:"address"`
	Port     int32  `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	// NodeName, instead of an address and a login, is the node of a machine that joins by a code
	// (POST /cluster-provisions/:name/code): one RLark reaches over no SSH, as one on the Internet.
	NodeName string `json:"node_name"`
	// TunnelEndpoint is the ip:port other sites dial for the machine's tunnel; empty, the address at port 51820.
	TunnelEndpoint string `json:"tunnel_endpoint"`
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

// provisionOf reads the making the request names; when it is not read, the request is answered and found is false.
func (g *Service) provisionOf(c *gin.Context) (p *rlarkv1alpha1.ClusterProvision, found bool) {
	p, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "get cluster provision: "+err.Error(), err)
		return nil, false
	}
	return p, true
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
	if err := c.ShouldBindJSON(&req); err != nil {
		g.http.RespondError(c, http.StatusBadRequest, g.http.CodeInvalidRequestBody, err.Error())
		return
	}
	for _, field := range []*string{&req.Site, &req.Cluster, &req.Address, &req.User, &req.TunnelEndpoint, &req.NodeName} {
		*field = strings.TrimSpace(*field)
	}
	if req.Cluster == "" {
		req.Cluster = apis.RLarkAgentNamespacePrefix + req.Site + "-" + req.Type
	}
	if req.Port == 0 {
		req.Port = 22
	}
	if req.TunnelEndpoint == "" {
		req.TunnelEndpoint = net.JoinHostPort(req.Address, strconv.Itoa(provisioning.TunnelPort))
	}
	if problem := clusterProvisionRequestProblem(req); problem != "" {
		g.http.RespondError(c, http.StatusBadRequest, g.http.CodeInvalidRequest, problem)
		return
	}
	p, err := g.createProvision(c.Request.Context(), req, g.http.Actor(c))
	if err != nil {
		g.respondProvisionError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": p})
}

// createProvision records the making a request asks for, when nothing it needs is held, and starts it.
func (g *Service) createProvision(
	ctx context.Context, req createClusterProvisionRequest, actor string,
) (*rlarkv1alpha1.ClusterProvision, error) {
	if err := g.provisionFree(ctx, req); err != nil {
		return nil, err
	}
	p, first := newProvision(req, actor)
	client := g.kubeClient.RlinfV1alpha1().ClusterProvisions()
	created, err := client.Create(ctx, p, metav1.CreateOptions{})
	if err != nil {
		return nil, fmt.Errorf("create cluster provision: %w", err)
	}
	created.Status = p.Status
	if created, err = client.UpdateStatus(ctx, created, metav1.UpdateOptions{}); err != nil {
		return nil, fmt.Errorf("write the cluster provision's status: %w", err)
	}
	g.newProvisionRun(created.Name, req.Password).start(ctx, first)
	return created, nil
}

// newProvision is the record of the making a request asks for, and the stage it starts at.
func newProvision(req createClusterProvisionRequest, actor string) (*rlarkv1alpha1.ClusterProvision, string) {
	p := &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: req.Cluster, Labels: map[string]string{provisioning.ClusterTypeLabel: req.Type}},
		Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: req.Site, NodeName: req.NodeName, RequestedBy: actor},
		Status:     rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: newStagedRunStatus(provisionStages)},
	}
	if req.NodeName == "" {
		p.Spec.Machine = &rlarkv1alpha1.ClusterProvisionMachine{
			Address: req.Address, Port: req.Port, User: req.User, TunnelEndpoint: req.TunnelEndpoint,
		}
		return p, provisionStages[0]
	}
	// The machine that joins by a code checks itself and brings its installer (the code's line).
	for _, stage := range []string{stagePrecheck, stageBundle} {
		setStage(&p.Status.StagedRunStatus, stage, rlarkv1alpha1.ClusterProvisionStageSkipped,
			"done by the line of the code on the machine", "")
	}
	p.Status.Facts.NodeName = req.NodeName
	return p, stageDeclare
}

// provisionFree refuses a making whose cluster, site or node name is held: by an earlier making, a cluster, a node
// or the SiteNetwork.
func (g *Service) provisionFree(ctx context.Context, req createClusterProvisionRequest) error {
	exists := func(message string) error {
		return &refusal{http.StatusConflict, g.http.CodeResourceAlreadyExists, message}
	}
	unavailable := func(err error) error {
		return &refusal{http.StatusServiceUnavailable, g.http.CodeNotConfigured, err.Error()}
	}
	// What an earlier making of the name left holds the site, the name and the machine until it is cleared.
	left, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(ctx, req.Cluster, metav1.GetOptions{})
	if err == nil {
		return exists(fmt.Sprintf("an earlier making of %s is left (%s, at stage %s): "+
			"retry it, or clear it (POST /api/v1/cluster-provisions/%s/clear) and start over",
			req.Cluster, left.Status.Phase, left.Status.Stage, req.Cluster))
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	if _, err := g.kubeClient.RlinfV1alpha1().Clusters().Get(ctx, req.Cluster, metav1.GetOptions{}); err == nil {
		return exists("a cluster " + req.Cluster + " already exists")
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	network, err := g.siteNetwork(ctx)
	if err != nil {
		return unavailable(err)
	}
	if provisioning.HasSite(network, req.Site) || provisioning.SiteOf(network, req.Cluster) != "" {
		return exists("the SiteNetwork already has site " + req.Site + " or cluster " + req.Cluster)
	}
	if _, err := g.currentRelease(ctx); err != nil {
		return unavailable(err)
	}
	if req.NodeName == "" {
		return nil
	}
	taken, err := g.nodeNameTaken(ctx, req.NodeName)
	if err != nil {
		return err
	}
	if taken != nil {
		return exists("a node named " + req.NodeName + " is already " + taken.String())
	}
	return nil
}

// clusterProvisionRequestProblem says what of a new cluster's request is invalid, if anything.
func clusterProvisionRequestProblem(req createClusterProvisionRequest) string {
	byCode := req.NodeName != ""
	switch {
	case !provisioning.ValidClusterType(req.Type):
		return "type must be gpu or robot"
	case len(validation.IsDNS1123Label(req.Site)) > 0:
		return "site must be lower-case letters, digits and -"
	case !strings.HasPrefix(req.Cluster, apis.RLarkAgentNamespacePrefix) || len(validation.IsDNS1123Label(req.Cluster)) > 0:
		return "cluster must start with " + apis.RLarkAgentNamespacePrefix + " and be lower-case letters, digits and -"
	case byCode && (req.Address != "" || req.User != "" || req.Password != ""):
		return "give node_name for a machine that joins by a code, or address, user and password for one RLark logs in to"
	case byCode && len(validation.IsDNS1123Label(req.NodeName)) > 0:
		return "node_name must be lower-case letters, digits and -"
	case byCode:
		return ""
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
	if err := c.ShouldBindJSON(&req); err != nil {
		g.http.RespondError(c, http.StatusBadRequest, g.http.CodeInvalidRequestBody, err.Error())
		return
	}
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	if err := retryRefusal("the making of "+p.Name, p.Status.Phase, p.Status.Stage, provisionStages); err != nil {
		g.respondProvisionError(c, err)
		return
	}
	p, err := g.resumeProvision(c.Request.Context(), p, req)
	if err != nil {
		g.respondProvisionError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": p})
}

// resumeProvision goes on with a stopped making from its stage, logging in as the request's user from now on when it
// gives one.
func (g *Service) resumeProvision(
	ctx context.Context, p *rlarkv1alpha1.ClusterProvision, req clusterProvisionRequest,
) (*rlarkv1alpha1.ClusterProvision, error) {
	if p.Spec.Machine != nil {
		update := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Update
		var err error
		if p, err = changeAccount(ctx, p, &p.Spec.Machine.User, req.User, update); err != nil {
			return nil, err
		}
	}
	if !g.newProvisionRun(p.Name, req.Password).start(ctx, p.Status.Stage) {
		return nil, conflict("the making of " + p.Name + " is running")
	}
	return p, nil
}

package workflow

import (
	"fmt"
	"net"
	"net/http"
	"slices"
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

// retryClusterProvisionRequest goes on from the stage a making stopped at. User, when given, is the account to log in
// to the machine with from now on (the one given first was refused).
type retryClusterProvisionRequest struct {
	Password string `json:"password"`
	User     string `json:"user"`
}

func (g *Service) HandleListClusterProvisions(c *gin.Context) {
	list, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().List(c.Request.Context(), metav1.ListOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "list cluster provisions: "+err.Error(), err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": list.Items})
}

func (g *Service) HandleGetClusterProvision(c *gin.Context) {
	p, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "get cluster provision: "+err.Error(), err)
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
	req.Site, req.Cluster, req.Address, req.User = strings.TrimSpace(req.Site), strings.TrimSpace(req.Cluster), strings.TrimSpace(req.Address), strings.TrimSpace(req.User)
	if req.Cluster == "" {
		req.Cluster = apis.RLarkAgentNamespacePrefix + req.Site + "-" + req.Type
	}
	if req.Port == 0 {
		req.Port = 22
	}
	req.TunnelEndpoint, req.NodeName = strings.TrimSpace(req.TunnelEndpoint), strings.TrimSpace(req.NodeName)
	byCode := req.NodeName != ""
	if req.TunnelEndpoint == "" {
		req.TunnelEndpoint = net.JoinHostPort(req.Address, strconv.Itoa(provisioning.TunnelPort))
	}
	if problem := clusterProvisionRequestProblem(req); problem != "" {
		g.http.RespondError(c, http.StatusBadRequest, g.http.CodeInvalidRequest, problem)
		return
	}
	ctx := c.Request.Context()
	if !g.provisionFree(c, req) {
		return
	}
	spec := rlarkv1alpha1.ClusterProvisionSpec{Site: req.Site, NodeName: req.NodeName, RequestedBy: g.http.Actor(c)}
	status, first := newProvisionStatus(), provisionStages[0]
	if byCode {
		// The machine checks itself and brings its installer (the code's line).
		first = stageDeclare
		for _, stage := range []string{stagePrecheck, stageBundle} {
			setStage(&status.Stages, &status.Stage, stage, rlarkv1alpha1.ClusterProvisionStageSkipped, "done by the line of the code on the machine", "")
		}
		status.Facts.NodeName = req.NodeName
	} else {
		spec.Machine = &rlarkv1alpha1.ClusterProvisionMachine{Address: req.Address, Port: req.Port, User: req.User, TunnelEndpoint: req.TunnelEndpoint}
	}
	client := g.kubeClient.RlinfV1alpha1().ClusterProvisions()
	p, err := client.Create(ctx, &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: req.Cluster, Labels: map[string]string{provisioning.ClusterTypeLabel: req.Type}},
		Spec:       spec,
	}, metav1.CreateOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "create cluster provision: "+err.Error(), err)
		return
	}
	p.Status = status
	if p, err = client.UpdateStatus(ctx, p, metav1.UpdateOptions{}); err != nil {
		g.http.RespondKubeError(c, "write the cluster provision's status: "+err.Error(), err)
		return
	}
	g.newProvisionRun(p.Name, []byte(req.Password)).start(ctx, first)
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": p})
}

// provisionFree refuses a making whose cluster, site or node name is held: by an earlier making, a cluster, a node
// or the SiteNetwork. It answers false, having responded, when the making cannot start.
func (g *Service) provisionFree(c *gin.Context, req createClusterProvisionRequest) bool {
	ctx := c.Request.Context()
	// What an earlier making of the name left holds the site, the name and the machine until it is cleared.
	if left, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(ctx, req.Cluster, metav1.GetOptions{}); err == nil {
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceAlreadyExists, fmt.Sprintf("an earlier making of %s is left (%s, at stage %s): retry it, or clear it (POST /api/v1/cluster-provisions/%s/clear) and start over", req.Cluster, left.Status.Phase, left.Status.Stage, req.Cluster))
		return false
	} else if !apierrors.IsNotFound(err) {
		g.http.RespondKubeError(c, err.Error(), err)
		return false
	}
	if _, err := g.kubeClient.RlinfV1alpha1().Clusters().Get(ctx, req.Cluster, metav1.GetOptions{}); err == nil {
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceAlreadyExists, "a cluster "+req.Cluster+" already exists")
		return false
	} else if !apierrors.IsNotFound(err) {
		g.http.RespondKubeError(c, err.Error(), err)
		return false
	}
	network, err := g.siteNetwork(ctx)
	if err != nil {
		g.http.RespondError(c, http.StatusServiceUnavailable, g.http.CodeNotConfigured, err.Error())
		return false
	}
	if provisioning.HasSite(network, req.Site) || provisioning.SiteOf(network, req.Cluster) != "" {
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceAlreadyExists, "the SiteNetwork already has site "+req.Site+" or cluster "+req.Cluster)
		return false
	}
	if _, err := g.currentRelease(ctx); err != nil {
		g.http.RespondError(c, http.StatusServiceUnavailable, g.http.CodeNotConfigured, err.Error())
		return false
	}
	if req.NodeName == "" {
		return true
	}
	taken, err := g.nodeNameTaken(ctx, req.NodeName)
	if err != nil {
		g.http.RespondKubeError(c, err.Error(), err)
		return false
	}
	if taken != "" {
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceAlreadyExists, "a node named "+req.NodeName+" is already "+taken)
	}
	return taken == ""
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
	case req.Address == "" || strings.ContainsAny(req.Address, " /:@") && net.ParseIP(req.Address) == nil:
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
	var req retryClusterProvisionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		g.http.RespondError(c, http.StatusBadRequest, g.http.CodeInvalidRequestBody, err.Error())
		return
	}
	ctx := c.Request.Context()
	p, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(ctx, c.Param("name"), metav1.GetOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "get cluster provision: "+err.Error(), err)
		return
	}
	if p.Status.Phase != rlarkv1alpha1.ClusterProvisionFailed {
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceConflict, "the making of "+p.Name+" is "+string(p.Status.Phase)+": only a stopped one is retried")
		return
	}
	if !slices.Contains(provisionStages, p.Status.Stage) {
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceConflict, "the recorded cluster provisioning stage is invalid")
		return
	}
	if p.Spec.Machine != nil && provisionNeedsMachine(p.Status.Stage) && req.Password == "" {
		g.http.RespondError(c, http.StatusBadRequest, g.http.CodeInvalidRequest, "stage "+p.Status.Stage+" logs in to the machine: its SSH password is required")
		return
	}
	if user := strings.TrimSpace(req.User); user != "" && p.Spec.Machine != nil && user != p.Spec.Machine.User {
		p.Spec.Machine.User = user
		if p, err = g.kubeClient.RlinfV1alpha1().ClusterProvisions().Update(ctx, p, metav1.UpdateOptions{}); err != nil {
			g.http.RespondKubeError(c, "change the machine's account: "+err.Error(), err)
			return
		}
	}
	if !g.newProvisionRun(p.Name, []byte(req.Password)).start(ctx, p.Status.Stage) {
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceConflict, "the making of "+p.Name+" is running")
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "data": p})
}

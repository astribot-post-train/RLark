package workflow

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

// CreateClusterProvisionRequest is what "new cluster" asks for: the new site, its first machine and how to log in
// to it. The password is used for this making only and kept nowhere.
type CreateClusterProvisionRequest struct {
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
func (req *CreateClusterProvisionRequest) fillIn() {
	for _, field := range []*string{&req.Site, &req.Cluster, &req.Address, &req.User, &req.TunnelEndpoint, &req.NodeName} {
		*field = strings.TrimSpace(*field)
	}
	req.Cluster = cmp.Or(req.Cluster, apis.RLarkAgentNamespacePrefix+req.Site+"-"+req.Type)
	req.Port = cmp.Or(req.Port, 22)
	req.TunnelEndpoint = provisioning.TunnelEndpoint(req.TunnelEndpoint, req.Address)
}

// problem says what of the request is invalid, if anything.
func (req *CreateClusterProvisionRequest) problem() string {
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

// CreateClusterProvision records the making a request asks for, when nothing it needs is held, and starts it.
func (g *Service) CreateClusterProvision(
	ctx context.Context, req CreateClusterProvisionRequest, actor string,
) (*rlarkv1alpha1.ClusterProvision, error) {
	req.fillIn()
	if problem := req.problem(); problem != "" {
		return nil, refuse.Invalid(problem)
	}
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
func newProvision(req CreateClusterProvisionRequest, actor string) (*rlarkv1alpha1.ClusterProvision, string) {
	p := &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: req.Cluster, Labels: map[string]string{provisioning.ClusterTypeLabel: req.Type}},
		Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: req.Site, NodeName: req.NodeName, RequestedBy: actor},
		Status:     rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: newStagedRunStatus(provisionStages)},
	}
	if req.NodeName == "" {
		p.Spec.Machine = &rlarkv1alpha1.ClusterProvisionMachine{SSHMachine: req.SSHMachine, TunnelEndpoint: req.TunnelEndpoint}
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
func (g *Service) provisionFree(ctx context.Context, req CreateClusterProvisionRequest) error {
	exists := func(message string) error {
		return refuse.New(http.StatusConflict, refuse.AlreadyExists, message)
	}
	unavailable := func(err error) error {
		return refuse.New(http.StatusServiceUnavailable, refuse.NotConfigured, err.Error())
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
	_, taken, err := g.nodeNameTaken(ctx, req.NodeName)
	if err == nil && taken != "" {
		return exists("a node named " + req.NodeName + " is already " + taken)
	}
	return err
}

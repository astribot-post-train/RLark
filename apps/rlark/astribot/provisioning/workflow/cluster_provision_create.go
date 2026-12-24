package workflow

import (
	"context"
	"fmt"
	"net/http"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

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
func (g *Service) provisionFree(ctx context.Context, req createClusterProvisionRequest) error {
	exists := func(message string) error {
		return &refusal{status: http.StatusConflict, kind: AlreadyExists, message: message}
	}
	unavailable := func(err error) error {
		return &refusal{status: http.StatusServiceUnavailable, kind: NotConfigured, message: err.Error()}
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

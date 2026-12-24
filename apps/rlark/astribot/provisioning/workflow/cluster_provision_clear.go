package workflow

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/gin-gonic/gin"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
)

// clearClusterProvisionRequest takes away a making that stopped, or what the making of a cluster that was deleted
// left. Password logs in to its machine to put it back as it was; MachineGone says the machine is not there to be
// put back (reinstalled, returned), and only RLark's own records go.
type clearClusterProvisionRequest struct {
	Password    string `json:"password"`
	User        string `json:"user"`
	MachineGone bool   `json:"machine_gone"`
}

// HandleClearClusterProvision answers POST /api/v1/cluster-provisions/:name/clear: a making that stopped half way,
// or the record of one whose cluster was deleted, is taken away so that the site, the cluster's name and the machine
// can be used again. Until then they are held: the SiteNetwork has the site, the control plane's name and the hub by
// its key, and a new cluster of the name is refused. It answers what it did, a line a step.
func (g *Service) HandleClearClusterProvision(c *gin.Context) {
	var req clearClusterProvisionRequest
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
	cluster, err := g.kubeClient.RlinfV1alpha1().Clusters().Get(ctx, p.Name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		g.http.RespondKubeError(c, err.Error(), err)
		return
	}
	listed := err == nil
	reached := slices.ContainsFunc(p.Status.Stages, func(s rlarkv1alpha1.ClusterProvisionStage) bool {
		return s.Name == stageControlPlane && s.State != rlarkv1alpha1.ClusterProvisionStagePending
	})
	switch {
	case p.UID == "":
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceConflict, "the provision has no UID")
		return
	case listed && !clusterBoundToProvision(cluster, p, types.UID(p.Annotations[provisionClusterReceipt])):
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceConflict, "the live Cluster UID is not bound to this provision")
		return
	case p.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded && listed:
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceConflict, "cluster "+p.Name+" is made and listed: delete the cluster first; clearing then takes away what its making declared")
		return
	case reached && p.Spec.Machine != nil && req.Password == "" && !req.MachineGone:
		g.http.RespondError(c, http.StatusBadRequest, g.http.CodeInvalidRequest, "the making reached the machine: give its SSH password so that the machine is put back too, or machine_gone when it is not there any more")
		return
	case p.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning || !g.provisions.start(p.Name):
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceConflict, "the making of "+p.Name+" is running")
		return
	}
	defer g.provisions.end(p.Name)
	password := []byte(req.Password)
	defer clear(password)
	if user := strings.TrimSpace(req.User); user != "" && p.Spec.Machine != nil {
		p.Spec.Machine.User = user
	}
	var clusterUID types.UID
	if listed {
		clusterUID = cluster.UID
	}
	steps, err := g.clearProvision(ctx, p, reached, password, clusterUID)
	if err != nil {
		status := http.StatusBadGateway
		if apierrors.IsConflict(err) {
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"success": false, "message": err.Error(), "steps": steps})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "steps": steps})
}

// clearProvision releases verified host and management state, then removes
// the original Cluster and provisioning record with delete preconditions.
func (g *Service) clearProvision(ctx context.Context, p *rlarkv1alpha1.ClusterProvision, reached bool, password []byte, clusterUID types.UID) ([]string, error) {
	network, _, err := g.getSiteNetwork(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := verifyProvisionNetwork(p, network); err != nil {
		return nil, err
	}
	step, err := g.clearProvisionMachine(ctx, p, reached, password)
	if err != nil {
		return nil, err
	}
	steps := []string{step}
	credentials := g.provisionCredentials(p.Name)
	for _, kind := range slices.Sorted(maps.Keys(credentials)) {
		namespace, name := credentials[kind].namespace, credentials[kind].name
		client := g.rawClient.CoreV1().Secrets(namespace)
		secret, err := client.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return steps, fmt.Errorf("read credential %s/%s: %w", namespace, name, err)
		}
		if !ownership.CredentialMatches(secret, p.UID) {
			steps = append(steps, fmt.Sprintf("kept credential %s/%s: it has no matching UID ownership record", namespace, name))
			continue
		}
		opts := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &secret.UID, ResourceVersion: &secret.ResourceVersion}}
		if err := client.Delete(ctx, name, opts); err != nil && !apierrors.IsNotFound(err) {
			return steps, fmt.Errorf("delete the credential %s/%s: %w", namespace, name, err)
		}
		steps = append(steps, fmt.Sprintf("deleted the credential %s/%s this making created", namespace, name))
	}
	step, err = g.clearProvisionNetwork(ctx, p)
	if err != nil {
		return steps, fmt.Errorf("take the making's declarations out of the SiteNetwork: %w", err)
	}
	steps = append(steps, step)
	if clusterUID != "" {
		opts := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &clusterUID}}
		if err := g.kubeClient.RlinfV1alpha1().Clusters().Delete(ctx, p.Name, opts); err != nil && !apierrors.IsNotFound(err) {
			return steps, fmt.Errorf("delete the Cluster the making listed: %w", err)
		}
		steps = append(steps, "deleted the cluster "+p.Name+" this making created")
	}
	opts := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &p.UID, ResourceVersion: &p.ResourceVersion}}
	if err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Delete(ctx, p.Name, opts); err != nil && !apierrors.IsNotFound(err) {
		return steps, fmt.Errorf("delete the record of the making: %w", err)
	}
	return append(steps, "deleted the record of this making"), nil
}

// clearProvisionMachine undoes what the stages did on the machine, when its password is given. A making that never
// reached the control-plane stage has only its installer and RLark's login key there.
func (g *Service) clearProvisionMachine(ctx context.Context, p *rlarkv1alpha1.ClusterProvision, reached bool, password []byte) (string, error) {
	switch {
	case p.Spec.Machine == nil:
		if err := g.withdrawCode(ctx, p); err != nil {
			return "", err
		}
		return "machine " + p.Spec.NodeName + ": its code and what it handed over are deleted; if it already is the control plane, run sudo " +
			provisioning.BootstrapDir + "/station-bootstrap control-plane undo on it", nil
	case (len(password) == 0 || p.Status.HostKey == "") && !reached:
		return "machine " + p.Spec.Machine.Address + " untouched (no password, or gone): the making had begun no control plane on it; RLark's login key may be in root's authorized_keys", nil
	case len(password) == 0 || p.Status.HostKey == "":
		return "machine " + p.Spec.Machine.Address + " untouched (no password, or gone): undo its old control plane on it before using it again", nil
	}
	machine, _, err := g.provisionDial(ctx, *p.Spec.Machine, password, password, p.Status.HostKey, "")
	if err != nil {
		return "", fmt.Errorf("log in to %s@%s: %w", p.Spec.Machine.User, p.Spec.Machine.Address, err)
	}
	defer func() { _ = machine.Close() }()
	if !reached {
		return "machine " + p.Spec.Machine.Address + ": removed RLark's login key; the making had begun no control plane on it, and its installer stays", provisioning.ForgetLoginKey(ctx, machine)
	}
	// A removal begun on the machine goes to its end, also when the administrator's browser leaves.
	out, err := machine.Run(context.WithoutCancel(ctx), hostScript("clear-provision-host", hostScriptParams{Owner: string(p.UID)}), nil, nil)
	if err != nil {
		return "", fmt.Errorf("put the machine back: %w", err)
	}
	if err := provisioning.ForgetLoginKey(ctx, machine); err != nil {
		return "", err
	}
	return "machine " + p.Spec.Machine.Address + ": removed RLark's login key and the control plane and tunnel this making created (" +
		provisioning.LastLine(out, "control plane") + "); the tunnel key and installer stay on the machine", nil
}

// clearProvisionNetwork takes the provision's own declarations out of the SiteNetwork. Station admissions and
// enrollments belong to individual nodes, so provisioning leaves them alone.
func (g *Service) clearProvisionNetwork(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	facts := p.Status.Facts
	cleared := false
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		network, found, err := g.getSiteNetwork(ctx)
		if err != nil || !found {
			return err
		}
		owned, err := verifyProvisionNetwork(p, network)
		if err != nil || !owned {
			return err
		}
		network.Spec.Names = slices.DeleteFunc(network.Spec.Names, func(n stationv1alpha1.SiteNetworkName) bool {
			return n.Name == controlPlaneName(p.Name) && n.Address == facts.TunnelAddress
		})
		// Site names are unique; a site left without clusters was this making's alone.
		for i, site := range network.Spec.Sites {
			if site.Name == p.Spec.Site && slices.Contains(site.Clusters, p.Name) {
				site.Clusters = slices.DeleteFunc(site.Clusters, func(cluster string) bool { return cluster == p.Name })
				network.Spec.Sites[i] = site
				if len(site.Clusters) == 0 {
					network.Spec.Sites = slices.Delete(network.Spec.Sites, i, i+1)
					// A reach to a site that is gone makes the whole SiteNetwork invalid.
					for j := range network.Spec.Sites {
						network.Spec.Sites[j].Reaches = slices.DeleteFunc(network.Spec.Sites[j].Reaches, func(to string) bool { return to == p.Spec.Site })
					}
				}
				break
			}
		}
		provisioning.RemoveNode(network, p.Name, facts.NodeName, facts.PublicKey, facts.TunnelAddress)
		delete(network.Annotations, siteProvisionAnnotation(p.Name))
		_, err = g.updateSiteNetwork(ctx, network)
		cleared = err == nil
		return err
	})
	if cleared {
		return "SiteNetwork: removed the site declarations this making created", err
	}
	return "SiteNetwork: nothing to remove", err
}

// An incomplete ownership receipt must keep the provisioning record available
// for recovery. An absent declaration, including one already cleared, is safe.
func verifyProvisionNetwork(p *rlarkv1alpha1.ClusterProvision, network *stationv1alpha1.SiteNetwork) (bool, error) {
	owner, receipt := provisionNetworkReceipt(p, network)
	present, matches := provisionNetworkDeclared(p, network)
	if owner == "" && !present {
		return false, nil
	}
	if p.UID == "" || network.UID == "" || owner != receipt || !matches {
		return false, apierrors.NewConflict(stationidentity.SiteNetworkGVR.GroupResource(), network.Name,
			fmt.Errorf("cannot verify SiteNetwork declarations for provisioning record %s", p.Name))
	}
	return true, nil
}

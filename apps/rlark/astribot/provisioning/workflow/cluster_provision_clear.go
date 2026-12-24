package workflow

import (
	"cmp"
	"context"
	"errors"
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
	p, found := g.provisionOf(c)
	if !found {
		return
	}
	clearing, err := g.startProvisionClear(c.Request.Context(), p, req)
	if err != nil {
		g.respondProvisionError(c, err)
		return
	}
	defer g.provisions.end(p.Name)
	defer clear(clearing.password)
	if err := clearing.run(c.Request.Context()); err != nil {
		c.JSON(clearStoppedStatus(err), gin.H{"success": false, "message": err.Error(), "steps": clearing.steps})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "steps": clearing.steps})
}

// provisionClear takes away what a making left, and then its record.
type provisionClear struct {
	g *Service
	p *rlarkv1alpha1.ClusterProvision
	// cluster is the Cluster of the making's name, if there is one.
	cluster *rlarkv1alpha1.Cluster
	// reached: the making's control-plane stage began on its machine.
	reached bool
	// password logs in to the machine; without one the machine is left as it is.
	password []byte
	steps    clearSteps
}

// startProvisionClear holds the making for its clear, which logs in as the request's user when it gives one, or says why
// it cannot be cleared.
func (g *Service) startProvisionClear(
	ctx context.Context, p *rlarkv1alpha1.ClusterProvision, req clearClusterProvisionRequest,
) (*provisionClear, error) {
	cluster, err := g.kubeClient.RlinfV1alpha1().Clusters().Get(ctx, p.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		cluster = nil
	} else if err != nil {
		return nil, err
	}
	reached := stageBegun(p.Status.Stages, stageControlPlane)
	if err := g.clearRefusal(p, cluster, reached && req.Password == "" && !req.MachineGone); err != nil {
		return nil, err
	}
	if p.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning || !g.provisions.start(p.Name) {
		return nil, conflict("the making of " + p.Name + " is running")
	}
	if p.Spec.Machine != nil {
		p.Spec.Machine.User = cmp.Or(strings.TrimSpace(req.User), p.Spec.Machine.User)
	}
	return &provisionClear{g: g, p: p, cluster: cluster, reached: reached, password: []byte(req.Password)}, nil
}

// clearRefusal is why the making cannot be cleared, if it cannot: cluster is the Cluster of its name, if there is one, and
// machineUnsettled that it reached the machine, of which the request says nothing.
func (g *Service) clearRefusal(p *rlarkv1alpha1.ClusterProvision, cluster *rlarkv1alpha1.Cluster, machineUnsettled bool) error {
	switch {
	case cluster != nil && !clusterBoundToProvision(cluster, p, types.UID(p.Annotations[provisionClusterReceipt])):
		return conflict("the live Cluster UID is not bound to this provision")
	case cluster != nil && p.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded:
		return conflict("cluster " + p.Name + " is made and listed: delete the cluster first; clearing then takes away what its making declared")
	case machineUnsettled && p.Spec.Machine != nil:
		return &refusal{http.StatusBadRequest, g.http.CodeInvalidRequest,
			"the making reached the machine: give its SSH password so that the machine is put back too, or machine_gone when it is not there any more"}
	}
	return nil
}

// run releases verified host and management state, then removes the original Cluster and provisioning record with delete
// preconditions.
func (r *provisionClear) run(ctx context.Context) error {
	g, p := r.g, r.p
	// Declarations that are not the making's own stop the clear before the machine is touched.
	declared := false
	network, err := g.siteNetwork(ctx)
	if err == nil {
		declared, err = verifyProvisionNetwork(p, network)
	}
	if err != nil && !errors.Is(err, errNoSiteNetwork) {
		return err
	}
	if err := r.machine(ctx); err != nil {
		return err
	}
	if err := r.credentials(ctx); err != nil {
		return err
	}
	if !declared {
		r.steps.did("SiteNetwork: nothing to remove")
	} else if err := r.network(ctx); err != nil {
		return fmt.Errorf("take the making's declarations out of the SiteNetwork: %w", err)
	}
	if r.cluster != nil {
		reserved := *metav1.NewPreconditionDeleteOptions(string(r.cluster.UID))
		if err := g.kubeClient.RlinfV1alpha1().Clusters().Delete(ctx, p.Name, reserved); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete the Cluster the making listed: %w", err)
		}
		r.steps.did("deleted the cluster %s this making created", p.Name)
	}
	provisions := g.kubeClient.RlinfV1alpha1().ClusterProvisions()
	if err := provisions.Delete(ctx, p.Name, deleteAsRead(p)); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete the record of the making: %w", err)
	}
	r.steps.did("deleted the record of this making")
	return nil
}

// credentials deletes the credentials this making wrote, and keeps those of another writer.
func (r *provisionClear) credentials(ctx context.Context) error {
	credentials := r.g.provisionCredentials(r.p.Name)
	for _, kind := range slices.Sorted(maps.Keys(credentials)) {
		namespace, name := credentials[kind].namespace, credentials[kind].name
		client := r.g.rawClient.CoreV1().Secrets(namespace)
		secret, err := client.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read credential %s/%s: %w", namespace, name, err)
		}
		if !ownership.CredentialMatches(secret, r.p.UID) {
			r.steps.did("kept credential %s/%s: it has no matching UID ownership record", namespace, name)
			continue
		}
		if err := client.Delete(ctx, name, deleteAsRead(secret)); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete the credential %s/%s: %w", namespace, name, err)
		}
		r.steps.did("deleted the credential %s/%s this making created", namespace, name)
	}
	return nil
}

// machine undoes what the stages did on the machine, when its password is given. A making that never reached the
// control-plane stage has only its installer and RLark's login key there.
func (r *provisionClear) machine(ctx context.Context) error {
	p := r.p
	if p.Spec.Machine == nil {
		if err := r.g.withdrawCode(ctx, p); err != nil {
			return err
		}
		r.steps.did("machine %s: its code and what it handed over are deleted; "+
			"if it already is the control plane, run sudo %s/station-bootstrap control-plane undo on it", p.Spec.NodeName, provisioning.BootstrapDir)
		return nil
	}
	address := p.Spec.Machine.Address
	untouched := len(r.password) == 0 || p.Status.HostKey == ""
	switch {
	case untouched && !r.reached:
		r.steps.did("machine %s untouched (no password, or gone): the making had begun no control plane on it; "+
			"RLark's login key may be in root's authorized_keys", address)
		return nil
	case untouched:
		r.steps.did("machine %s untouched (no password, or gone): undo its old control plane on it before using it again", address)
		return nil
	}
	login := provisionLoginOf(p)
	login.Password, login.SudoPassword = r.password, r.password
	machine, _, err := r.g.provisionDial(ctx, login)
	if err != nil {
		return fmt.Errorf("log in to %s@%s: %w", p.Spec.Machine.User, address, err)
	}
	defer func() { _ = machine.Close() }()
	if !r.reached {
		if err := provisioning.ForgetLoginKey(ctx, machine); err != nil {
			return err
		}
		r.steps.did("machine %s: removed RLark's login key; the making had begun no control plane on it, and its installer stays", address)
		return nil
	}
	// A removal begun on the machine goes to its end, also when the administrator's browser leaves.
	out, err := machine.Run(context.WithoutCancel(ctx), provisionHostScript(p.UID, "clear_host"), nil, nil)
	if err != nil {
		return fmt.Errorf("put the machine back: %w", err)
	}
	if err := provisioning.ForgetLoginKey(ctx, machine); err != nil {
		return err
	}
	r.steps.did("machine %s: removed RLark's login key and the control plane and tunnel this making created (%s); "+
		"the tunnel key and installer stay on the machine", address, provisioning.LastLine(out, "control plane"))
	return nil
}

// network takes the provision's own declarations out of the SiteNetwork. Station admissions and enrollments belong to
// individual nodes, so provisioning leaves them alone.
func (r *provisionClear) network(ctx context.Context) error {
	p, facts := r.p, r.p.Status.Facts
	_, err := r.g.editSiteNetwork(ctx, func(network *stationv1alpha1.SiteNetwork) error {
		// Undoing the control plane took minutes, in which an administrator may have changed them.
		if _, err := verifyProvisionNetwork(p, network); err != nil {
			return err
		}
		network.Spec.Names = slices.DeleteFunc(network.Spec.Names, func(n stationv1alpha1.SiteNetworkName) bool {
			return n.Name == controlPlaneName(p.Name) && n.Address == facts.TunnelAddress
		})
		provisioning.RemoveClusterFromSite(network, p.Spec.Site, p.Name)
		provisioning.RemoveNode(network, p.Name, facts.NodeName, facts.PublicKey, facts.TunnelAddress)
		delete(network.Annotations, siteProvisionAnnotation(p.Name))
		return nil
	})
	if err != nil {
		return err
	}
	r.steps.did("SiteNetwork: removed the site declarations this making created")
	return nil
}

// An incomplete ownership receipt must keep the provisioning record available
// for recovery. An absent declaration, including one already cleared, is safe.
func verifyProvisionNetwork(p *rlarkv1alpha1.ClusterProvision, network *stationv1alpha1.SiteNetwork) (bool, error) {
	owner, receipt := provisionNetworkReceipt(p, network)
	present, matches := provisionNetworkDeclared(p, network)
	if owner == "" && !present {
		return false, nil
	}
	if owner != receipt || !matches {
		return false, apierrors.NewConflict(stationidentity.SiteNetworkGVR.GroupResource(), network.Name,
			fmt.Errorf("cannot verify SiteNetwork declarations for provisioning record %s", p.Name))
	}
	return true, nil
}

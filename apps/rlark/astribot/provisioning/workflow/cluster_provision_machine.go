package workflow

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/storageconfig"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func (r *provisionRun) precheck(ctx context.Context) (string, error) {
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	facts, readback, err := provisioning.ReadMachine(ctx, machine, provisioning.DiskFloor)
	r.p.Status.Facts = facts
	if err != nil {
		return readback, err
	}
	if len(validation.IsDNS1123Label(facts.NodeName)) > 0 {
		return readback, fmt.Errorf("the machine's hostname %q is not a node name (lower-case letters, digits and -)", facts.NodeName)
	}
	if _, taken, err := r.g.nodeNameTaken(ctx, facts.NodeName); err != nil {
		return readback, err
	} else if taken != "" {
		return readback, fmt.Errorf("a node named %s is already %s: rename the machine (hostnamectl set-hostname) and retry", facts.NodeName, taken)
	}
	return readback, nil
}

func (r *provisionRun) bundle(ctx context.Context) (string, error) {
	facts := &r.p.Status.Facts
	installed, readback, err := r.sendInstaller(ctx, provisioning.InstalledBundle{
		SHA256: facts.BundleSHA256, PublicKey: facts.PublicKey, RegistryCA: facts.RegistryCA,
	})
	facts.BundleSHA256, facts.PublicKey, facts.RegistryCA = installed.SHA256, installed.PublicKey, installed.RegistryCA
	return readback, err
}

// sshMachine is the first machine of a making RLark logs in to: the site's first hub.
type sshMachine struct{ *provisionRun }

func (r sshMachine) declare(ctx context.Context) (string, error) {
	readback, err := r.declareSite(ctx, "hub, endpoint "+r.p.Spec.Machine.TunnelEndpoint)
	if err != nil {
		return "", err
	}
	node := r.p.Status.Facts.NodeName
	if _, err := r.g.declaredDocument(ctx, r.p.Name, node, 0,
		"station-controller has published no tunnel document for "+node+" in 2 min (SiteNetwork status.declared)"); err != nil {
		return readback, err
	}
	return readback + "; status.declared holds its tunnel document", nil
}

// declareProvisionHub declares the machine RLark logs in to as the site's hub; management is the management machine's name.
func declareProvisionHub(network *stationv1alpha1.SiteNetwork, p *rlarkv1alpha1.ClusterProvision, management string) {
	facts, endpoint := p.Status.Facts, p.Spec.Machine.TunnelEndpoint
	if provisioning.PrivateEndpoint(endpoint) {
		reachNeighbors(network, p, management)
	}
	provisioning.DeclareHub(network, provisioning.Hub{
		Cluster: p.Name, Node: facts.NodeName, TunnelAddress: facts.TunnelAddress, PrivateAddress: facts.PrivateAddress,
		PublicKey: facts.PublicKey, Endpoint: endpoint,
	})
}

// reachNeighbors makes the new site and those on the network of its hub's private endpoint reach each other.
func reachNeighbors(network *stationv1alpha1.SiteNetwork, p *rlarkv1alpha1.ClusterProvision, management string) {
	facts := p.Status.Facts
	neighbors := provisioning.NeighborSites(network, provisioning.OwnSubnet(facts.PrivateAddress, facts.Routes))
	// The Gateway logged in from the management machine to the endpoint's address (a router forwarding to a
	// machine behind it, on a routed LAN): the management machine's site dials the endpoint too.
	if host, _, _ := net.SplitHostPort(p.Spec.Machine.TunnelEndpoint); host == p.Spec.Machine.Address {
		address := provisioning.NameAddress(network.Spec.Names, management)
		for _, node := range network.Spec.Nodes {
			if node.Address == address {
				neighbors = append(neighbors, provisioning.SiteOf(network, node.ClusterID))
			}
		}
	}
	for _, neighbor := range neighbors {
		if neighbor != "" && neighbor != p.Spec.Site {
			provisioning.AddReach(network, p.Spec.Site, neighbor)
		}
	}
}

func (r sshMachine) controlPlane(ctx context.Context) (string, error) {
	p := r.p
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	facts := p.Status.Facts
	document, err := r.g.takenDeclaration(ctx, p.Name, facts.NodeName)
	if err != nil {
		return "", err
	}
	if _, err := machine.Run(ctx, provisionHostScript(p.UID, "claim_host"), nil, nil); err != nil {
		return "", fmt.Errorf("claim the control-plane host: %w", err)
	}
	// The machine's tunnel first, waited for on its peers' reports (tunnelWait): the installer's own wait for a
	// handshake (station-gateway --await-peers) has no Station API to ask on a declared hub.
	if _, err := machine.Run(ctx, provisionHostScript(p.UID, "start_tunnel"), strings.NewReader(document), nil); err != nil {
		return "", err
	}
	wait := tunnelWait{
		run: r.stagedRun, stage: stageControlPlane, self: p.Name + "/" + facts.NodeName, document: document,
		endpoint: p.Spec.Machine.TunnelEndpoint,
	}
	tunnel, err := wait.await(ctx)
	if err != nil {
		return tunnel, err
	}
	out, err := r.installControlPlane(ctx, machine)
	if err != nil {
		return tunnel, err
	}
	if ready := provisioning.OutputValues(out)["ready"]; ready != "True" {
		return tunnel + "; node " + facts.NodeName + " Ready=" + ready,
			fmt.Errorf("the control plane is made, but node %s is not Ready", facts.NodeName)
	}
	// The management plane reaches the API through the tunnel: the first handshake shows the hub's UDP port is open.
	readback := fmt.Sprintf("%s; node %s Ready; %s", tunnel, facts.NodeName, provisioning.LastLine(out, "Done"))
	if err := r.g.awaitAPI(ctx, facts.TunnelAddress); err != nil {
		return readback, fmt.Errorf("%w (does UDP %s reach the machine?)", err, p.Spec.Machine.TunnelEndpoint)
	}
	return readback + "; the API answers at " + facts.TunnelAddress + ":6443 through the tunnel", nil
}

// installControlPlane runs the installer on the machine, bound to this making before it starts and with the UID of the
// cluster it made recorded after, so that a clear knows both for its own.
func (r sshMachine) installControlPlane(ctx context.Context, machine provisioning.Machine) (string, error) {
	p := r.p
	if _, err := machine.Run(ctx, provisionHostScript(p.UID, "bind_installer"), nil, nil); err != nil {
		return "", fmt.Errorf("bind the installer to this making: %w", err)
	}
	out, err := machine.Run(ctx, provisioning.ControlPlaneScript(p.Status.Facts), nil,
		func(line string) { r.line(ctx, stageControlPlane, line) })
	// Recorded also when the installer failed: a cluster it had completed is then this making's to undo.
	_, recordErr := machine.Run(ctx, provisionHostScript(p.UID, "record_host_cluster"), nil, nil)
	if err == nil && recordErr != nil {
		err = fmt.Errorf("record the host's Kubernetes cluster UID: %w", recordErr)
	}
	return out, err
}

// awaitAPI waits until the management plane reaches a new control plane's API at its tunnel address.
func (g *Service) awaitAPI(ctx context.Context, tunnelAddress string) error {
	address := net.JoinHostPort(tunnelAddress, "6443")
	late := func() string {
		return "the management plane does not reach the API at " + address + " through the tunnel"
	}
	return g.await(2*time.Minute, late, func() (bool, error) {
		err := g.apiDial(ctx, address)
		return err == nil, err
	})
}

func dialAPI(ctx context.Context, address string) error {
	connection, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return connection.Close()
}

// needAdmin reads the cluster's administrator credential from the machine, once in a run, into memory only. The
// API is reached at the control plane's tunnel address, by the name its certificate holds.
func (r *provisionRun) needAdmin(ctx context.Context) (*rest.Config, error) {
	if r.admin != nil {
		return r.admin, nil
	}
	kubeconfig, err := r.first().adminConf(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the cluster's admin.conf: %w", err)
	}
	config, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("the cluster's admin.conf: %w", err)
	}
	config.Host = "https://" + net.JoinHostPort(r.p.Status.Facts.TunnelAddress, "6443")
	config.ServerName = r.p.Status.Facts.ControlPlaneName
	r.admin = config
	return config, nil
}

func (r sshMachine) adminConf(ctx context.Context) ([]byte, error) {
	machine, err := r.needMachine(ctx)
	if err != nil {
		return nil, err
	}
	out, err := machine.Run(ctx, "cat /etc/kubernetes/admin.conf", nil, nil)
	return []byte(out), err
}

// giveStorage gives the new cluster every S3 storage every other cluster has. One that a cloud's clusters mount at an
// endpoint of their own network is mounted at the Gateway's own, which is reachable from anywhere.
func (r sshMachine) giveStorage(ctx context.Context) (string, error) {
	g, cluster := r.g, r.p.Name
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	var others []string
	for _, c := range clusters.Items {
		if c.Name != cluster {
			others = append(others, c.Name)
		}
	}
	added, err := storageconfig.AddClusterToSiteClasses(ctx, g.rawClient, g.namespace, cluster, others)
	if err != nil {
		return "", err
	}
	if len(added) == 0 {
		return "no storage every cluster has", nil
	}
	return "storages " + strings.Join(added, ", "), nil
}

// putBack undoes what the stages did on the machine, when its password is given. A making that never reached the
// control-plane stage has only its installer and RLark's login key there.
func (r sshMachine) putBack(ctx context.Context, reached bool, steps *clearSteps) error {
	p := r.p
	machine := machineClear{
		address: p.Spec.Machine.Address, dial: r.dial, nothingBegun: "the making had begun no control plane on it",
		stillThere: "undo its old control plane on it before using it again",
	}
	if reached {
		machine.undo = func(machine provisioning.Machine) (string, error) {
			// A removal begun on the machine goes to its end, also when the administrator's browser leaves.
			out, err := machine.Run(context.WithoutCancel(ctx), provisionHostScript(p.UID, "clear_host"), nil, nil)
			if err != nil {
				return "", fmt.Errorf("put the machine back: %w", err)
			}
			return fmt.Sprintf("removed RLark's login key and the control plane and tunnel this making created (%s)",
				provisioning.LastLine(out, "control plane")), nil
		}
	}
	return machine.run(ctx, len(r.password) == 0 || p.Status.HostKey == "", steps)
}

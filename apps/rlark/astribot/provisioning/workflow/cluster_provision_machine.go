package workflow

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// DialFunc logs in to the machine with its password; sudoPassword is what its sudo asks for. A hostKey (SHA256
// fingerprint) or hostKeyAlgorithm that is not empty is what the machine must show; an empty hostKey takes the key it
// shows, which is answered.
type DialFunc func(ctx context.Context, machine rlarkv1alpha1.ClusterProvisionMachine, password, sudoPassword []byte, hostKey, hostKeyAlgorithm string) (provisioning.Machine, string, error)

func (r *provisionRun) precheck(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	facts, readback, err := provisioning.ReadMachine(ctx, machine, provisioning.DiskFloor)
	p.Status.Facts = facts
	if err != nil {
		return readback, err
	}
	if facts.NodeName == "" || len(facts.NodeName) > 63 || strings.ContainsAny(facts.NodeName, "._ ") || strings.Trim(facts.NodeName, "-") != facts.NodeName {
		return readback, fmt.Errorf("the machine's hostname %q is not a node name (lower-case letters, digits and -)", facts.NodeName)
	}
	if taken, err := r.g.nodeNameTaken(ctx, facts.NodeName); err != nil {
		return readback, err
	} else if taken != nil {
		return readback, fmt.Errorf("a node named %s is already %s: rename the machine (hostnamectl set-hostname) and retry", facts.NodeName, taken)
	}
	return readback, nil
}

// nodeNameHolder is what holds a node's name: a node of cluster, or the SiteNetwork's declaration for it.
type nodeNameHolder struct {
	cluster  string
	declared bool
}

func (h nodeNameHolder) String() string {
	if h.declared {
		return "declared in the SiteNetwork for " + h.cluster
	}
	return "a node of " + h.cluster
}

// nodeNameTaken is what holds the node name already, or nil.
func (g *Service) nodeNameTaken(ctx context.Context, name string) (*nodeNameHolder, error) {
	nodes, err := g.kubeClient.RlinfV1alpha1().Nodes("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	for _, node := range nodes.Items {
		if node.Name == name {
			return &nodeNameHolder{cluster: node.Namespace}, nil
		}
	}
	network, err := g.siteNetwork(ctx)
	if err != nil {
		return nil, err
	}
	for _, node := range network.Spec.Nodes {
		if node.NodeName == name {
			return &nodeNameHolder{cluster: node.ClusterID, declared: true}, nil
		}
	}
	return nil, nil
}

func (r *provisionRun) bundle(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	release, err := r.g.currentRelease(ctx)
	if err != nil {
		return "", err
	}
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	installed, readback, err := provisioning.SendInstaller(ctx, r.g.stationBootstrap, machine, release.Registry, p.Status.Facts.BundleSHA256, func(line string) { r.line(ctx, stageBundle, line) })
	facts := &p.Status.Facts
	facts.BundleSHA256, facts.PublicKey, facts.RegistryCA = installed.SHA256, installed.PublicKey, installed.RegistryCA
	return readback, err
}

func (r *provisionRun) controlPlane(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	if p.Spec.Machine == nil {
		return r.awaitCodeMachine(ctx, p)
	}
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	facts := p.Status.Facts
	network, err := r.g.siteNetwork(ctx)
	if err != nil {
		return "", err
	}
	document := provisioning.Declared(network, p.Name, facts.NodeName)
	if document == "" {
		return "", fmt.Errorf("the SiteNetwork publishes no tunnel document for %s (status.declared): station-controller has not taken the declaration", facts.NodeName)
	}
	if _, err := machine.Run(ctx, provisionHostScript(p.UID, "claim_host"), nil, nil); err != nil {
		return "", fmt.Errorf("claim the control-plane host: %w", err)
	}
	// The machine's tunnel first, waited for on its peers' reports (tunnelWait): the installer's own wait for a
	// handshake (station-gateway --await-peers) has no Station API to ask on a declared hub.
	if _, err := machine.Run(ctx, provisionHostScript(p.UID, "start_tunnel"), strings.NewReader(document), nil); err != nil {
		return "", err
	}
	var seen rlarkv1alpha1.NodeJoinFacts
	tunnel, err := tunnelWait{g: r.g, machine: machine, self: p.Name + "/" + facts.NodeName, document: document, endpoint: p.Spec.Machine.TunnelEndpoint, since: joinClock(), facts: &seen,
		say: func(message string) { r.line(ctx, stageControlPlane, message) }}.await(ctx)
	if err != nil {
		return tunnel, err
	}
	out, err := r.installControlPlane(ctx, machine, p, document)
	if err != nil {
		return tunnel, err
	}
	if ready := provisioning.OutputValues(out)["ready"]; ready != "True" {
		return tunnel + "; node " + facts.NodeName + " Ready=" + ready, fmt.Errorf("the control plane is made, but node %s is not Ready", facts.NodeName)
	}
	// The management plane reaches the API through the tunnel: the first handshake shows the hub's UDP port is open.
	readback := fmt.Sprintf("%s; node %s Ready; %s", tunnel, facts.NodeName, provisioning.LastLine(out, "Done"))
	if err := reachAPI(ctx, facts.TunnelAddress); err != nil {
		return readback, fmt.Errorf("%w (does UDP %s reach the machine?)", err, p.Spec.Machine.TunnelEndpoint)
	}
	return readback + "; the API answers at " + facts.TunnelAddress + ":6443 through the tunnel", nil
}

// installControlPlane runs the installer on the machine, bound to this making before it starts and with the UID of the
// cluster it made recorded after, so that a clear knows both for its own.
func (r *provisionRun) installControlPlane(ctx context.Context, machine provisioning.Machine, p *rlarkv1alpha1.ClusterProvision, document string) (string, error) {
	if _, err := machine.Run(ctx, provisionHostScript(p.UID, "bind_installer"), nil, nil); err != nil {
		return "", fmt.Errorf("bind the installer to this making: %w", err)
	}
	out, err := machine.Run(ctx, provisioning.ControlPlaneScript(p.Status.Facts), strings.NewReader(document), func(line string) { r.line(ctx, stageControlPlane, line) })
	// Recorded also when the installer failed: a cluster it had completed is then this making's to undo.
	_, recordErr := machine.Run(ctx, provisionHostScript(p.UID, "record_host_cluster"), nil, nil)
	if err == nil && recordErr != nil {
		err = fmt.Errorf("record the host's Kubernetes cluster UID: %w", recordErr)
	}
	return out, err
}

// reachAPI waits until the management plane reaches a new control plane's API at its tunnel address.
var reachAPI = func(ctx context.Context, tunnelAddress string) error {
	address := net.JoinHostPort(tunnelAddress, "6443")
	var dialErr error
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
		var connection net.Conn
		if connection, dialErr = (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", address); dialErr == nil {
			return connection.Close()
		}
	}
	return fmt.Errorf("the management plane does not reach the API at %s through the tunnel: %w", address, dialErr)
}

// needAdmin reads the cluster's administrator credential from the machine, once in a run, into memory only. The
// API is reached at the control plane's tunnel address, by the name its certificate holds.
func (r *provisionRun) needAdmin(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (*rest.Config, error) {
	if r.admin != nil {
		return r.admin, nil
	}
	kubeconfig, err := r.adminConf(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("read the cluster's admin.conf: %w", err)
	}
	config, err := clientcmd.RESTConfigFromKubeConfig(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("the cluster's admin.conf: %w", err)
	}
	config.Host = "https://" + net.JoinHostPort(p.Status.Facts.TunnelAddress, "6443")
	config.ServerName = p.Status.Facts.ControlPlaneName
	r.admin = config
	return config, nil
}

// adminConf reads the administrator's kubeconfig from the machine, or from what a machine that joined by a code handed over.
func (r *provisionRun) adminConf(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) ([]byte, error) {
	if p.Spec.Machine == nil {
		secret, err := r.g.handedOver(ctx, p)
		if err != nil {
			return nil, err
		}
		return secret.Data[stationidentity.ControlPlaneKubeconfig], nil
	}
	machine, err := r.needMachine(ctx)
	if err != nil {
		return nil, err
	}
	out, err := machine.Run(ctx, "cat /etc/kubernetes/admin.conf", nil, nil)
	return []byte(out), err
}

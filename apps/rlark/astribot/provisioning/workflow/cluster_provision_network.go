package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/yaml"
)

func fromUnstructured[T any](u *unstructured.Unstructured) (*T, error) {
	var out T
	return &out, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &out)
}

func toUnstructured(obj any) (*unstructured.Unstructured, error) {
	raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return nil, err
	}
	return &unstructured.Unstructured{Object: raw}, nil
}

// siteNetwork reads the one SiteNetwork, in which a new site and its hubs are declared.
func (g *Service) siteNetwork(ctx context.Context) (*stationv1alpha1.SiteNetwork, error) {
	network, found, err := g.getSiteNetwork(ctx)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errors.New("there is no SiteNetwork (station-system/default): a new site is declared in it")
	}
	return network, nil
}

// getSiteNetwork reads station-system/default, returning an empty SiteNetwork and found=false when absent.
func (g *Service) getSiteNetwork(ctx context.Context) (*stationv1alpha1.SiteNetwork, bool, error) {
	object, err := g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(machineNamespace).Get(ctx, "default", metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return &stationv1alpha1.SiteNetwork{}, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read the SiteNetwork: %w", err)
	}
	network, err := fromUnstructured[stationv1alpha1.SiteNetwork](object)
	return network, err == nil, err
}

// updateSiteNetwork writes the SiteNetwork back as read and changed, and answers the generation that holds it.
func (g *Service) updateSiteNetwork(ctx context.Context, network *stationv1alpha1.SiteNetwork) (int64, error) {
	object, err := toUnstructured(network)
	if err != nil {
		return 0, err
	}
	written, err := g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(machineNamespace).Update(ctx, object, metav1.UpdateOptions{})
	if err != nil {
		return 0, err
	}
	return written.GetGeneration(), nil
}

func (g *Service) networkEnrollment(ctx context.Context, namespace, name string) (*stationv1alpha1.NetworkEnrollment, error) {
	object, err := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return fromUnstructured[stationv1alpha1.NetworkEnrollment](object)
}

// admissionAddresses are the tunnel addresses the node admissions hold (pinned, or allocated by station-controller):
// a machine that joined by a code has its address there, not in the SiteNetwork.
func (g *Service) admissionAddresses(ctx context.Context) ([]string, error) {
	admissions, err := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list node admissions: %w", err)
	}
	var out []string
	for i := range admissions.Items {
		admission, err := fromUnstructured[stationv1alpha1.NodeAdmission](&admissions.Items[i])
		if err != nil {
			return nil, fmt.Errorf("decode node admission %s: %w", admissions.Items[i].GetName(), err)
		}
		for _, address := range []string{admission.Spec.Address, admission.Status.Address, admission.Status.JoinAddress} {
			if address != "" {
				out = append(out, address)
			}
		}
	}
	return out, nil
}

// memberGet reads path of a cluster's own API into into; false when the API has no such object.
func (g *Service) memberGet(ctx context.Context, cluster, path string, into any) (bool, error) {
	resp, err := g.hooks.ProxyKubeRequest(ctx, http.MethodGet, provisionAgentID(cluster), path, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("%s answered %d", path, resp.StatusCode)
	}
	return true, json.NewDecoder(resp.Body).Decode(into)
}

// clusterNetworks are the Pod and Service networks of a cluster, as its API shows them: kubeadm's configuration, each
// node's Pod CIDR, and the /16 around the API's own Service address.
func (g *Service) clusterNetworks(ctx context.Context, cluster string) ([]netip.Prefix, error) {
	var kubeadm corev1.ConfigMap
	var nodes corev1.NodeList
	var service corev1.Service
	for path, into := range map[string]any{
		"api/v1/namespaces/kube-system/configmaps/kubeadm-config": &kubeadm,
		"api/v1/nodes": &nodes,
		"api/v1/namespaces/default/services/kubernetes": &service,
	} {
		if _, err := g.memberGet(ctx, cluster, path, into); err != nil {
			return nil, err
		}
	}
	var config struct {
		Networking struct {
			PodSubnet     string `json:"podSubnet"`
			ServiceSubnet string `json:"serviceSubnet"`
		} `json:"networking"`
	}
	// A configuration that does not parse adds no network: the nodes and the Service still show theirs.
	_ = yaml.Unmarshal([]byte(kubeadm.Data["ClusterConfiguration"]), &config)
	cidrs := strings.Split(config.Networking.PodSubnet+","+config.Networking.ServiceSubnet, ",")
	for _, node := range nodes.Items {
		cidrs = append(cidrs, node.Spec.PodCIDRs...)
	}
	if service.Spec.ClusterIP != "" {
		cidrs = append(cidrs, service.Spec.ClusterIP+"/16")
	}
	var networks []netip.Prefix
	for _, cidr := range cidrs {
		if prefix, err := netip.ParsePrefix(strings.TrimSpace(cidr)); err == nil && prefix.Addr().Is4() {
			networks = append(networks, prefix.Masked())
		}
	}
	return networks, nil
}

func (r *provisionRun) declare(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
	facts := &p.Status.Facts
	release, err := r.g.currentRelease(ctx)
	if err != nil {
		return "", err
	}
	facts.Release = release.Name
	registryHost, _, err := net.SplitHostPort(release.Registry)
	if err != nil {
		return "", fmt.Errorf("the release's registry %q is not host:port", release.Registry)
	}
	server, err := url.Parse(r.g.serverAddress)
	if err != nil || server.Hostname() == "" {
		return "", fmt.Errorf("the Gateway's --server-address %q names no host", r.g.serverAddress)
	}
	origin, unread, err := r.g.declareNetworks(ctx, p, registryHost, server.Hostname())
	if err != nil {
		return "", err
	}
	as := "leaf"
	if p.Spec.Machine != nil {
		as = "hub, endpoint " + p.Spec.Machine.TunnelEndpoint
	}
	readback := fmt.Sprintf("site %s; %s → %s; node %s at %s, %s; %s → %s; Pod %s, Service %s",
		p.Spec.Site, facts.ControlPlaneName, facts.TunnelAddress, facts.NodeName, facts.TunnelAddress, as, registryHost, origin, facts.PodSubnet, facts.ServiceSubnet)
	if len(unread) > 0 {
		readback += "; not read (offline): " + strings.Join(unread, ", ")
	}
	if p.Spec.Machine == nil {
		return readback, nil
	}
	if _, err := r.g.declaredDocument(ctx, p.Name, facts.NodeName, 0,
		"station-controller has published no tunnel document for "+facts.NodeName+" in 2 min (SiteNetwork status.declared)"); err != nil {
		return readback, err
	}
	return readback + "; status.declared holds its tunnel document", nil
}

// declareNetworks chooses the provision's address and subnets, declares them in the SiteNetwork and records them in the
// provision. One making at a time: the next one sees what this one chose in its record.
func (g *Service) declareNetworks(ctx context.Context, p *rlarkv1alpha1.ClusterProvision, registryHost, server string) (origin string, unread []string, err error) {
	g.declaring.Lock()
	defer g.declaring.Unlock()
	taken, otherAddresses, unread, err := g.takenNetworks(ctx, p)
	if err != nil {
		return "", nil, err
	}
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		network, err := g.siteNetwork(ctx)
		if err != nil {
			return err
		}
		if origin, err = checkProvisionSite(network, p, server); err != nil {
			return err
		}
		// station-controller gives admissions their addresses meanwhile: they are read right before the choice.
		admitted, err := g.admissionAddresses(ctx)
		if err != nil {
			return err
		}
		if err := allocateProvisionNetwork(network, p, taken, append(admitted, otherAddresses...)); err != nil {
			return err
		}
		if err := editProvisionSiteNetwork(network, p, registryHost, origin, server); err != nil {
			return err
		}
		_, err = g.updateSiteNetwork(ctx, network)
		return err
	})
	if err != nil {
		return "", nil, err
	}
	return origin, unread, g.writeProvisionStatus(ctx, p.Name, func(status *rlarkv1alpha1.ClusterProvisionStatus) { status.Facts = p.Status.Facts })
}

// checkProvisionSite refuses a site or cluster the SiteNetwork already has elsewhere, and a SiteNetwork without the
// names a new site needs; it answers the origin registry's address.
func checkProvisionSite(network *stationv1alpha1.SiteNetwork, p *rlarkv1alpha1.ClusterProvision, server string) (string, error) {
	origin := provisioning.NameAddress(network.Spec.Names, provisioning.OriginName)
	switch site := provisioning.SiteOf(network, p.Name); {
	case site != "" && site != p.Spec.Site:
		return "", fmt.Errorf("the SiteNetwork already has %s in site %s", p.Name, site)
	case site == "" && provisioning.HasSite(network, p.Spec.Site):
		return "", fmt.Errorf("the SiteNetwork already has a site %s", p.Spec.Site)
	case origin == "":
		return "", fmt.Errorf("the SiteNetwork's names have no %s: a new site pulls its images from it", provisioning.OriginName)
	case provisioning.NameAddress(network.Spec.Names, server) == "":
		return "", fmt.Errorf("the SiteNetwork's names have no %s: a new cluster's agent reaches RLark by it", server)
	}
	return origin, nil
}

// takenNetworks are the Pod and Service networks and tunnel addresses other clusters hold: other makings' records
// and, until the provision has chosen its subnets, every online cluster's own API. unread names
// the clusters that were offline and so not read.
func (g *Service) takenNetworks(ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (taken []netip.Prefix, addresses, unread []string, err error) {
	others, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list cluster provisions: %w", err)
	}
	for _, other := range others.Items {
		if other.Name != p.Name {
			addresses = append(addresses, other.Status.Facts.TunnelAddress)
			taken = appendPrefixes(taken, other.Status.Facts.PodSubnet, other.Status.Facts.ServiceSubnet)
		}
	}
	if p.Status.Facts.PodSubnet != "" {
		return taken, addresses, nil, nil
	}
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list clusters: %w", err)
	}
	for _, cluster := range clusters.Items {
		switch {
		case cluster.Name == p.Name:
		case cluster.Status.Phase != rlarkv1alpha1.ClusterOnline && cluster.Status.Phase != rlarkv1alpha1.ClusterDowngraded:
			unread = append(unread, cluster.Name)
		default:
			networks, err := g.clusterNetworks(ctx, cluster.Name)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("read the networks of %s: %w", cluster.Name, err)
			}
			taken = append(taken, networks...)
		}
	}
	return taken, addresses, unread, nil
}

// appendPrefixes is taken with every cidr that parses.
func appendPrefixes(taken []netip.Prefix, cidrs ...string) []netip.Prefix {
	for _, cidr := range cidrs {
		if prefix, err := netip.ParsePrefix(cidr); err == nil {
			taken = append(taken, prefix)
		}
	}
	return taken
}

// allocateProvisionNetwork names the provision's control plane and gives it its tunnel address (the one the SiteNetwork
// declares for it, or the lowest free) and, once, Pod and Service subnets free of every network in sight. An address
// chosen before is held by the SiteNetwork alone: when the update that declared it was refused, another may have it.
func allocateProvisionNetwork(network *stationv1alpha1.SiteNetwork, p *rlarkv1alpha1.ClusterProvision, taken []netip.Prefix, otherAddresses []string) error {
	facts := &p.Status.Facts
	facts.ControlPlaneName = controlPlaneName(p.Name)
	node, _ := provisioning.DeclaredNode(network, p.Name, facts.NodeName)
	facts.TunnelAddress = cmp.Or(provisioning.NameAddress(network.Spec.Names, facts.ControlPlaneName), node.Address)
	var err error
	if facts.TunnelAddress == "" {
		if facts.TunnelAddress, err = provisioning.AllocateAddress(network, otherAddresses); err != nil {
			return err
		}
	}
	if facts.PodSubnet == "" {
		taken = appendPrefixes(slices.Clone(taken), append([]string{network.Spec.Pool}, facts.Routes...)...)
		for _, node := range network.Spec.Nodes {
			for _, advertised := range node.Advertise {
				taken = appendPrefixes(taken, advertised.CIDR)
			}
		}
		if facts.PodSubnet, facts.ServiceSubnet, err = provisioning.ChooseSubnets(taken); err != nil {
			return err
		}
	}
	return nil
}

// editProvisionSiteNetwork declares the provision's site, control-plane name and, for a machine RLark logs in to,
// its hub, under a receipt that proves the declarations are this provision's. management is the name the global
// names give the management machine, where the Gateway runs.
func editProvisionSiteNetwork(network *stationv1alpha1.SiteNetwork, p *rlarkv1alpha1.ClusterProvision, registryHost, origin, management string) error {
	facts := p.Status.Facts
	receiptKey := siteProvisionAnnotation(p.Name)
	receipt := siteProvisionReceipt(p.UID, network.UID, facts.ControlPlaneName, facts.NodeName, facts.TunnelAddress, facts.PublicKey, p.Spec.Site)
	existing := network.Annotations[receiptKey]
	declared := provisioning.SiteOf(network, p.Name) != "" || provisioning.NameAddress(network.Spec.Names, facts.ControlPlaneName) != ""
	if existing != receipt && (existing != "" || declared) {
		return fmt.Errorf("the SiteNetwork declaration for %s does not belong to this provision", p.Name)
	}
	metav1.SetMetaDataAnnotation(&network.ObjectMeta, receiptKey, receipt)
	if provisioning.NameAddress(network.Spec.Names, facts.ControlPlaneName) == "" {
		network.Spec.Names = append(network.Spec.Names, stationv1alpha1.SiteNetworkName{Name: facts.ControlPlaneName, Address: facts.TunnelAddress})
	}
	if !provisioning.HasSite(network, p.Spec.Site) {
		// Mesh: the site's later hubs reach its control plane, which is on its first hub's tunnel address.
		network.Spec.Sites = append(network.Spec.Sites, stationv1alpha1.SiteNetworkSite{
			Name: p.Spec.Site, Clusters: []string{p.Name}, Mesh: true,
			Names: []stationv1alpha1.SiteNetworkName{{Name: registryHost, Address: origin}},
		})
	}
	// A machine that joins by a code is a leaf, declared by its admission.
	if p.Spec.Machine == nil {
		return nil
	}
	if provisioning.PrivateEndpoint(p.Spec.Machine.TunnelEndpoint) {
		reachNeighbors(network, p, management)
	}
	provisioning.WithHub(network, provisioning.HubEntry(p.Name, facts.NodeName, facts.TunnelAddress, facts.PrivateAddress, facts.PublicKey, p.Spec.Machine.TunnelEndpoint))
	return nil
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

// declareHub declares a machine of a cluster's site as a hub by its key, at a tunnel address of its own (the one it
// has, or the lowest free), and answers that address and the SiteNetwork's generation that holds the declaration.
func (g *Service) declareHub(ctx context.Context, cluster, node, privateAddress, publicKey, endpoint string) (string, int64, error) {
	admitted, err := g.admissionAddresses(ctx)
	if err != nil {
		return "", 0, err
	}
	address := ""
	generation := int64(0)
	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		network, err := g.siteNetwork(ctx)
		if err != nil {
			return err
		}
		if provisioning.SiteOf(network, cluster) == "" {
			return fmt.Errorf("no site of the SiteNetwork has the cluster %s", cluster)
		}
		declared, _ := provisioning.DeclaredNode(network, cluster, node)
		if address = declared.Address; address == "" {
			if address, err = provisioning.AllocateAddress(network, admitted); err != nil {
				return err
			}
		}
		provisioning.WithHub(network, provisioning.HubEntry(cluster, node, address, privateAddress, publicKey, endpoint))
		generation, err = g.updateSiteNetwork(ctx, network)
		return err
	})
	return address, generation, err
}

// declaredDocument waits for the first tunnel document station-controller publishes for a node declared by its key, from
// a SiteNetwork of generation or later; late says that it did not in 2 min.
func (g *Service) declaredDocument(ctx context.Context, cluster, node string, generation int64, late string) (string, error) {
	document := ""
	err := await(2*time.Minute, func() string { return late }, func() (bool, error) {
		network, err := g.siteNetwork(ctx)
		if err != nil {
			return false, err
		}
		document = provisioning.Declared(network, cluster, node)
		return document != "" && network.Status.ObservedGeneration >= generation, nil
	})
	return document, err
}

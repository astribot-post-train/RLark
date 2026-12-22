package controller

import (
	"context"
	"fmt"
	"slices"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// topology is the SiteNetwork's sites as network.Compute takes them, with
// what the hubs of a site with discovery look for there.
func (r *NetworkReconciler) topology(ctx context.Context, spec stationv1alpha1.SiteNetworkSpec) (network.Topology, networkSites, error) {
	looked, err := r.classDiscovery(ctx)
	if err != nil {
		return network.Topology{}, networkSites{}, err
	}
	machineKeys, err := r.machineHostKeys(ctx)
	if err != nil {
		return network.Topology{}, networkSites{}, err
	}
	sites := networkSites{siteOfCluster: map[string]string{}, siteDeclared: map[string]bool{}}
	topology := network.Topology{Pool: spec.Pool, MTU: int(spec.MTU), Interface: spec.Interface, ListenPort: int(spec.ListenPort), KeepaliveSeconds: int(spec.KeepaliveSeconds), Names: spec.Names}
	for _, site := range spec.Sites {
		computed := network.Site{Name: site.Name, Mesh: site.Mesh, Reaches: site.Reaches, Relay: site.Relay, Names: site.Names, DNS: site.DNS, LeafUplink: site.LeafUplink, LeavesLocalOnly: site.LeavesLocalOnly}
		if site.Discovery != nil && site.Discovery.Enabled && (len(looked.HostKeys) > 0 || site.Discovery.IncludeUnclassified) {
			computed.DiscoveryFrom = site.Discovery.From.ClusterID + "/" + site.Discovery.From.NodeName
			computed.Discovery = siteDiscovery(looked, *site.Discovery, machineKeys[site.Name])
		}
		topology.Sites = append(topology.Sites, computed)
		sites.siteDeclared[site.Name] = true
		for _, cluster := range site.Clusters {
			sites.siteOfCluster[cluster] = site.Name
		}
	}
	return topology, sites, nil
}

// classDiscovery is what the hubs of every site look for: the factory host
// keys of every NodeClass, at the SSH ports of their entry devices.
func (r *NetworkReconciler) classDiscovery(ctx context.Context) (network.Discovery, error) {
	var classes stationv1alpha1.NodeClassList
	if err := r.reader.List(ctx, &classes); err != nil {
		return network.Discovery{}, fmt.Errorf("list NodeClasses: %w", err)
	}
	looked := network.Discovery{RelayPort: network.DiscoveryRelayPort}
	for _, class := range classes.Items {
		if class.Spec.Discovery == nil || class.Spec.Access == nil {
			continue
		}
		looked.HostKeys = append(looked.HostKeys, class.Spec.Discovery.HostKeyFingerprints...)
		if port := int(class.Spec.Access.Entry.Port); !slices.Contains(looked.Ports, port) {
			looked.Ports = append(looked.Ports, port)
		}
	}
	slices.Sort(looked.Ports)
	return looked, nil
}

// machineHostKeys are, by site, the keys its own machines' entry devices are
// known by. A machine that joined was given a key of its own; looked for by
// it, it is seen at whatever address its lease gives it next.
func (r *NetworkReconciler) machineHostKeys(ctx context.Context) (map[string][]string, error) {
	var machines stationv1alpha1.MachineList
	if err := r.reader.List(ctx, &machines, client.InNamespace(r.network.Namespace)); err != nil {
		return nil, fmt.Errorf("list Machines: %w", err)
	}
	keys := map[string][]string{}
	for _, machine := range machines.Items {
		if key := machine.Status.Entry.HostKeyFingerprint; key != "" && machineClassName(&machine) != "" {
			keys[machine.Spec.Site] = append(keys[machine.Spec.Site], key)
		}
	}
	return keys, nil
}

// siteDiscovery is what the hubs of one site look for, and where.
func siteDiscovery(looked network.Discovery, declared stationv1alpha1.SiteNetworkDiscovery, machineKeys []string) *network.Discovery {
	looked.HostKeys = slices.Concat(looked.HostKeys, machineKeys)
	slices.Sort(looked.HostKeys)
	looked.HostKeys = slices.Compact(looked.HostKeys)
	looked.Ranges, looked.IntervalSeconds = declared.Ranges, int(declared.IntervalSeconds)
	looked.IncludeUnclassified = declared.IncludeUnclassified
	looked.SSHPorts = make([]int, len(declared.SSHPorts))
	for i, port := range declared.SSHPorts {
		looked.SSHPorts[i] = int(port)
	}
	return &looked
}

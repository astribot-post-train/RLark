package nodeadmission

import (
	"context"
	"fmt"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// Bootstrap supplies the verified Station API endpoints and artifact digest.
type Bootstrap interface {
	Address() string
	TunnelAddress() string
	Digest(context.Context, string) (string, error)
}

// leafUplinkOf returns the device a machine of this admission stands behind, when its site declares one: the
// SiteNetwork's entry for the node names the site, or else the admission, or else the site of its cluster.
func leafUplinkOf(network *v1alpha1.SiteNetwork, clusterID, nodeName, site string) string {
	for _, node := range network.Spec.Nodes {
		if node.ClusterID == clusterID && node.NodeName == nodeName && node.Site != "" {
			site = node.Site
		}
	}
	for _, entry := range network.Spec.Sites {
		ofCluster := site == "" && slices.Contains(entry.Clusters, clusterID)
		if (entry.Name == site || ofCluster) && entry.LeafUplink != nil {
			return entry.LeafUplink.Gateway
		}
	}
	return ""
}

func stationAPIFor(network *v1alpha1.SiteNetwork, clusterID, nodeName string, bootstrap Bootstrap) string {
	keyed := func(node v1alpha1.SiteNetworkNode) bool {
		return node.ClusterID == clusterID && node.NodeName == nodeName && node.PublicKey != ""
	}
	if slices.ContainsFunc(network.Spec.Nodes, keyed) {
		return bootstrap.TunnelAddress()
	}
	return bootstrap.Address()
}

// siteCommand is the one line the operator runs on the machine. It fetches the CA unverified, checks it against the
// digest it carries, and verifies every connection after that with it. A machine behind a device of its own first makes
// the device let it out, running the device's setup only if it is, byte for byte, the file Station API serves now.
func (svc Service) siteCommand(ctx context.Context, admission View, join joinCode) (string, error) {
	device, err := svc.deviceOf(ctx, admission, join)
	if err != nil {
		return "", err
	}
	stationAPI := stationAPIFor(join.network, admission.ClusterID, admission.NodeName, svc.Bootstrap)
	return renderScript("site-command.sh.tmpl", struct {
		codeValues
		Device *leafDevice
	}{codeValues{stationAPI, join.caDigest, join.code}, device})
}

// leafDevice is a machine's own device, which has to let the machine out: where and as whom its setup is run, and the
// digest of that setup.
type leafDevice struct{ User, Address, SetupDigest string }

// deviceOf is the device of a machine of a class that stands behind one (NodeClass, uplink) on a site that says
// where it is (leafUplink); nil for any other machine.
func (svc Service) deviceOf(ctx context.Context, admission View, join joinCode) (*leafDevice, error) {
	address, class := leafUplinkOf(join.network, admission.ClusterID, admission.NodeName, admission.Site), admission.NodeClass
	if address == "" || class == "" {
		return nil, nil
	}
	declared, err := typedobject.Get[v1alpha1.NodeClass](ctx, svc.Client.Resource(stationresource.NodeClassGVR), class)
	if err != nil {
		return nil, fmt.Errorf("read NodeClass %s: %w", class, err)
	}
	if declared.Spec.Uplink == nil || declared.Spec.Access == nil {
		return nil, nil
	}
	setupDigest, err := svc.Bootstrap.Digest(ctx, "/b/"+join.code+"/uplink")
	if err != nil {
		return nil, fmt.Errorf("read the uplink setup of NodeClass %s: %w", class, err)
	}
	return &leafDevice{User: declared.Spec.Access.Entry.User, Address: address, SetupDigest: setupDigest}, nil
}

package stationidentity

import (
	"context"
	"fmt"
	"slices"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// AdmissionBootstrap supplies the verified Station API endpoints and artifact digest.
type AdmissionBootstrap interface {
	Address() string
	TunnelAddress() string
	Digest(context.Context, string) (string, error)
}

// leafUplinkOf returns the device a machine of this admission stands
// behind, when its site declares one: the SiteNetwork's entry for the node
// names the site, or else the admission, or else the site of its cluster.
func leafUplinkOf(network *v1alpha1.SiteNetwork, clusterID, nodeName, site string) string {
	for _, node := range network.Spec.Nodes {
		if node.ClusterID == clusterID && node.NodeName == nodeName && node.Site != "" {
			site = node.Site
		}
	}
	for _, entry := range network.Spec.Sites {
		its := entry.Name == site
		if site == "" {
			its = slices.Contains(entry.Clusters, clusterID)
		}
		if its && entry.LeafUplink != nil && entry.LeafUplink.Gateway != "" {
			return entry.LeafUplink.Gateway
		}
	}
	return ""
}

func stationAPIFor(network *v1alpha1.SiteNetwork, clusterID, nodeName string, bootstrap AdmissionBootstrap) string {
	for _, node := range network.Spec.Nodes {
		if node.ClusterID == clusterID && node.NodeName == nodeName && node.PublicKey != "" {
			return bootstrap.TunnelAddress()
		}
	}
	return bootstrap.Address()
}

// siteCommand is the one line the operator runs on the machine. The machine
// has no CA of ours yet: the line fetches the CA unverified, checks it
// against the digest it carries, and verifies every connection after that
// with it. A machine behind a device of its own first makes the device let
// it out, running the device's setup only if it is, byte for byte, the file
// Station API serves now.
func (svc AdmissionService) siteCommand(ctx context.Context, admission Admission, join joinCode) (string, error) {
	device, err := svc.leafDevice(ctx, admission, join)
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

// leafDevice is the device of a machine of a class that stands behind one (NodeClass, uplink) on a site that says
// where it is (leafUplink); nil for any other machine.
func (svc AdmissionService) leafDevice(ctx context.Context, admission Admission, join joinCode) (*leafDevice, error) {
	address, class := leafUplinkOf(join.network, admission.ClusterID, admission.NodeName, admission.Site), admission.NodeClass
	if address == "" || class == "" {
		return nil, nil
	}
	object, err := svc.Client.Resource(NodeClassGVR).Get(ctx, class, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("read NodeClass %s: %w", class, err)
	}
	declared := typed[v1alpha1.NodeClass](object.Object).Spec
	if declared.Uplink == nil || declared.Access == nil || declared.Access.Entry.User == "" {
		return nil, nil
	}
	digest, err := svc.Bootstrap.Digest(ctx, "/b/"+join.code+"/uplink")
	if err != nil {
		return nil, fmt.Errorf("read the uplink setup of NodeClass %s: %w", class, err)
	}
	return &leafDevice{User: declared.Access.Entry.User, Address: address, SetupDigest: digest}, nil
}

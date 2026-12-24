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
		if site != "" && entry.Name != site || site == "" && !slices.Contains(entry.Clusters, clusterID) {
			continue
		}
		if entry.LeafUplink != nil && entry.LeafUplink.Gateway != "" {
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

// The lines a command is made of: %[1]s is Station API's address, %[2]s the digest of its CA and %[3]s the code.
const (
	// fetchWithCode ends in the URL of the code's script, which a caller may extend, and holds no single quote.
	fetchWithCode = `c=$(mktemp) && curl --connect-timeout 15 -fsSk https://%[1]s/v1/bootstrap/ca -o $c && echo "%[2]s  $c" | sha256sum -c - && curl -fsS --cacert $c https://%[1]s/b/%[3]s`

	joinLine = fetchWithCode + ` | sudo sh`

	// uplinkLine runs the setup of digest %[6]s on the machine's own device, %[4]s@%[5]s.
	uplinkLine = `ssh -t %[4]s@%[5]s 'f=$(mktemp) ` + fetchWithCode + `/uplink -o $f && echo "%[6]s  $f" | sha256sum -c - && sudo sh $f' && `
)

// siteCommand is the one line the operator runs on the machine. The machine
// has no CA of ours yet: the line fetches the CA unverified, checks it
// against the digest it carries, and verifies every connection after that
// with it. A machine of a class that stands behind a device of its own
// (NodeClass, uplink) on a site that says where that device is (leafUplink)
// first makes the device let it out, running the device's setup only if it
// is, byte for byte, the file Station API serves now.
func (svc AdmissionService) siteCommand(ctx context.Context, admission Admission, join joinCode) (string, error) {
	address := stationAPIFor(join.network, admission.ClusterID, admission.NodeName, svc.Bootstrap)
	command := fmt.Sprintf(joinLine, address, join.caDigest, join.code)
	gateway, class := leafUplinkOf(join.network, admission.ClusterID, admission.NodeName, admission.Site), admission.NodeClass
	if gateway == "" || class == "" {
		return command, nil
	}
	object, err := svc.Client.Resource(NodeClassGVR).Get(ctx, class, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("read NodeClass %s: %w", class, err)
	}
	declared := typed[v1alpha1.NodeClass](object.Object).Spec
	if declared.Uplink == nil || declared.Access == nil || declared.Access.Entry.User == "" {
		return command, nil
	}
	digest, err := svc.Bootstrap.Digest(ctx, "/b/"+join.code+"/uplink")
	if err != nil {
		return "", fmt.Errorf("read the uplink setup of NodeClass %s: %w", class, err)
	}
	return fmt.Sprintf(uplinkLine, address, join.caDigest, join.code, declared.Access.Entry.User, gateway, digest) + command, nil
}

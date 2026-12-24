package discoveryscan

import (
	"bytes"
	"cmp"
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// SourceRule is what a site's discovery starts from.
const SourceRule = "from must name a Hub of the network"

// SettingsRequest asks for a site's discovery settings, on the version of the SiteNetwork its caller read.
type SettingsRequest struct {
	ResourceVersion string          `json:"resourceVersion"`
	Discovery       json.RawMessage `json:"discovery"`
}

// Settings are the discovery asked for the site: nil (null) takes the site's discovery away. enabled is required,
// intervalSeconds is 30 unless given, and each range is written as its network. The other bounds of both
// and of the ports are the SiteNetwork's schema's to check.
func (r SettingsRequest) Settings(site string) (*stationv1alpha1.SiteNetworkDiscovery, *refuse.Refusal) {
	switch {
	case r.ResourceVersion == "":
		return nil, refuse.Invalid("resourceVersion is required")
	case len(r.Discovery) == 0:
		return nil, refuse.Invalid("discovery is required")
	case len(validation.IsDNS1123Label(site)) != 0:
		return nil, refuse.Invalid("site must be a DNS label of at most 63 characters")
	case string(r.Discovery) == "null":
		return nil, nil
	}
	// These two take the place of the settings' own, to tell what was left out from false and 0.
	var value struct {
		stationv1alpha1.SiteNetworkDiscovery
		Enabled         *bool  `json:"enabled"`
		IntervalSeconds *int32 `json:"intervalSeconds"`
	}
	decoder := json.NewDecoder(bytes.NewReader(r.Discovery))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return nil, refuse.New(http.StatusBadRequest, refuse.InvalidBody, "the request must be one JSON object of the documented fields")
	}
	if value.Enabled == nil {
		return nil, refuse.Invalid("discovery.enabled is required")
	}
	discovery := &value.SiteNetworkDiscovery
	discovery.Enabled, discovery.IntervalSeconds = *value.Enabled, *cmp.Or(value.IntervalSeconds, new(int32(30)))
	for i, raw := range discovery.Ranges {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() < 22 {
			return nil, refuse.Invalid("ranges must be 1 to 8 different IPv4 prefixes of /22 or smaller (/22 to /32)")
		}
		discovery.Ranges[i] = prefix.Masked().String()
	}
	// The schema would never see a 0: it is left out of the written object and defaulted.
	if discovery.IntervalSeconds == 0 {
		return nil, refuse.Invalid("intervalSeconds must be between 10 and 3600")
	}
	return discovery, nil
}

// Configure gives the site of the network the discovery, whose source must be one of the network's Hubs, and returns
// what it was.
func Configure(
	network *stationv1alpha1.SiteNetwork, site string, discovery *stationv1alpha1.SiteNetworkDiscovery,
) (previous *stationv1alpha1.SiteNetworkDiscovery, refused *refuse.Refusal) {
	entry, refused := siteIn(network, site)
	if refused != nil {
		return nil, refused
	}
	if discovery != nil && !slices.ContainsFunc(network.Spec.Nodes, func(node stationv1alpha1.SiteNetworkNode) bool {
		return node.ClusterID == discovery.From.ClusterID && node.NodeName == discovery.From.NodeName && node.Role == "Hub"
	}) {
		return nil, refuse.Invalid(SourceRule)
	}
	previous, entry.Discovery = entry.Discovery, discovery
	return previous, nil
}

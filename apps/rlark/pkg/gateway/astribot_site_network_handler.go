package gateway

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

func discoverySourceString(from stationv1alpha1.SiteNetworkDiscoverySource) string {
	if from == (stationv1alpha1.SiteNetworkDiscoverySource{}) {
		return ""
	}
	return from.ClusterID + "/" + from.NodeName
}

type siteNetworkView struct {
	ResourceVersion string                            `json:"resourceVersion"`
	Generation      int64                             `json:"generation"`
	Sites           []stationv1alpha1.SiteNetworkSite `json:"sites"`
	Members         []map[string]any                  `json:"members"`
	NodeClasses     []map[string]any                  `json:"nodeClasses"`
	Status          map[string]any                    `json:"status"`
}

func siteNetworkViewOf(network *stationv1alpha1.SiteNetwork, classes []stationv1alpha1.NodeClass) siteNetworkView {
	view := siteNetworkView{
		ResourceVersion: network.ResourceVersion,
		Generation:      network.Generation,
		Sites:           append([]stationv1alpha1.SiteNetworkSite{}, network.Spec.Sites...),
		Members:         []map[string]any{},
		NodeClasses:     []map[string]any{},
		Status:          map[string]any{},
	}
	clusterSites := map[string]string{}
	for _, site := range view.Sites {
		for _, cluster := range site.Clusters {
			clusterSites[cluster] = site.Name
		}
	}
	for _, node := range network.Spec.Nodes {
		site := node.Site
		if site == "" {
			site = clusterSites[node.ClusterID]
		}
		member := map[string]any{"clusterID": node.ClusterID, "nodeName": node.NodeName, "site": site}
		if node.Role != "" {
			member["role"] = node.Role
		}
		if node.Address != "" {
			member["address"] = node.Address
		}
		view.Members = append(view.Members, member)
	}
	for i := range classes {
		class := &classes[i]
		if class.Spec.Access == nil || class.Spec.Discovery == nil {
			continue
		}
		item := map[string]any{"name": class.Name, "hasAccess": true, "hasDiscovery": true}
		if class.Spec.Access.Entry.Port != 0 {
			item["entryPort"] = class.Spec.Access.Entry.Port
		}
		fingerprints := class.Spec.Discovery.HostKeyFingerprints
		if fingerprints == nil {
			fingerprints = []string{}
		}
		item["hostKeyFingerprints"] = fingerprints
		view.NodeClasses = append(view.NodeClasses, item)
	}
	if statusObj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&network.Status); err == nil {
		view.Status = statusObj
		if declared, ok := view.Status["declared"].([]any); ok {
			for _, raw := range declared {
				entry, _ := raw.(map[string]any)
				delete(entry, "config")
			}
		}
	}
	// A SiteNetwork without status still answers with the arrays the console
	// expects, so a fresh site network does not read as a broken response.
	if _, ok := view.Status["conditions"]; !ok {
		view.Status["conditions"] = []any{}
	}
	if _, ok := view.Status["unreachable"]; !ok {
		view.Status["unreachable"] = []any{}
	}
	return view
}

func (g *Gateway) handleGetSiteNetwork(c *gin.Context) {
	network, err := typedobject.Get[stationv1alpha1.SiteNetwork](c.Request.Context(), g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(machineNamespace), "default")
	if err != nil {
		respondKubeError(c, "SiteNetwork request failed", err)
		return
	}
	classes, err := typedobject.List[stationv1alpha1.NodeClass](c.Request.Context(), g.stationClient.Resource(stationidentity.NodeClassGVR), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "NodeClass request failed", err)
		return
	}
	c.JSON(http.StatusOK, siteNetworkViewOf(&network, classes))
}

type updateSiteDiscoveryRequest struct {
	ResourceVersion string          `json:"resourceVersion"`
	Discovery       json.RawMessage `json:"discovery"`
}

func validateSiteDiscovery(discovery *stationv1alpha1.SiteNetworkDiscovery) error {
	if len(discovery.Ranges) < 1 || len(discovery.Ranges) > 8 {
		return fmt.Errorf("ranges must be 1 to 8 different IPv4 prefixes of /22 or smaller (/22 to /32)")
	}
	seen := make(map[string]struct{}, len(discovery.Ranges))
	for i, raw := range discovery.Ranges {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() < 22 {
			return fmt.Errorf("ranges must be 1 to 8 different IPv4 prefixes of /22 or smaller (/22 to /32)")
		}
		canonical := prefix.Masked().String()
		if _, exists := seen[canonical]; exists {
			return fmt.Errorf("ranges must be 1 to 8 different IPv4 prefixes of /22 or smaller (/22 to /32)")
		}
		seen[canonical] = struct{}{}
		discovery.Ranges[i] = canonical
	}
	if discovery.IntervalSeconds < 10 || discovery.IntervalSeconds > 3600 {
		return fmt.Errorf("intervalSeconds must be between 10 and 3600")
	}
	if len(discovery.From.ClusterID) == 0 || len(discovery.From.ClusterID) > 128 ||
		len(discovery.From.NodeName) == 0 || len(discovery.From.NodeName) > 253 {
		return fmt.Errorf("from must name a Hub of the network")
	}
	if len(discovery.SSHPorts) > 4 {
		return fmt.Errorf("sshPorts must have at most 4 ports")
	}
	seenPorts := map[int32]bool{}
	for _, port := range discovery.SSHPorts {
		if port < 1 || port > 65535 || seenPorts[port] {
			return fmt.Errorf("sshPorts must contain unique ports between 1 and 65535")
		}
		seenPorts[port] = true
	}
	return nil
}

// decodeSiteDiscovery reads a request's discovery: nil (null) takes the site's discovery away. enabled and from are
// required, intervalSeconds is 30 unless given. On a bad value it has answered.
func decodeSiteDiscovery(c *gin.Context, raw json.RawMessage) (*stationv1alpha1.SiteNetworkDiscovery, bool) {
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, true
	}
	var value struct {
		Enabled             *bool                                       `json:"enabled"`
		Ranges              []string                                    `json:"ranges"`
		IntervalSeconds     *int32                                      `json:"intervalSeconds"`
		From                *stationv1alpha1.SiteNetworkDiscoverySource `json:"from"`
		IncludeUnclassified bool                                        `json:"includeUnclassified,omitempty"`
		SSHPorts            []int32                                     `json:"sshPorts,omitempty"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "the request must be one JSON object of the documented fields")
		return nil, false
	}
	if value.Enabled == nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "discovery.enabled is required")
		return nil, false
	}
	if value.From == nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "from must name a Hub of the network")
		return nil, false
	}
	discovery := &stationv1alpha1.SiteNetworkDiscovery{Enabled: *value.Enabled, Ranges: value.Ranges, IntervalSeconds: *cmp.Or(value.IntervalSeconds, new(int32(30))),
		From: *value.From, IncludeUnclassified: value.IncludeUnclassified, SSHPorts: value.SSHPorts}
	if err := validateSiteDiscovery(discovery); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return nil, false
	}
	return discovery, true
}

// handleUpdateSiteDiscovery answers PUT /api/v1/station/site-network/sites/:site/discovery: the site's discovery
// settings, written on the version of the SiteNetwork the caller read. from must be a Hub of the network.
func (g *Gateway) handleUpdateSiteDiscovery(c *gin.Context) {
	var request updateSiteDiscoveryRequest
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	site := c.Param("site")
	switch {
	case request.ResourceVersion == "":
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "resourceVersion is required")
		return
	case len(request.Discovery) == 0:
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "discovery is required")
		return
	case len(validation.IsDNS1123Label(site)) != 0:
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "site must be a DNS label of at most 63 characters")
		return
	}
	discovery, ok := decodeSiteDiscovery(c, request.Discovery)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	siteNetworks := g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(machineNamespace)
	network, err := typedobject.Get[stationv1alpha1.SiteNetwork](ctx, siteNetworks, "default")
	if err != nil {
		respondKubeError(c, "SiteNetwork request failed", err)
		return
	}
	if network.ResourceVersion != request.ResourceVersion {
		respondError(c, http.StatusConflict, CodeResourceConflict, "the SiteNetwork changed meanwhile; reload and try again")
		return
	}
	index := slices.IndexFunc(network.Spec.Sites, func(entry stationv1alpha1.SiteNetworkSite) bool { return entry.Name == site })
	if index < 0 {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "site not found")
		return
	}
	previous := network.Spec.Sites[index].Discovery
	if discovery != nil {
		if err := validateSiteDiscoveryMember(&network, discovery.From); err != nil {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
			return
		}
		if _, err := g.stationClient.Resource(stationidentity.RLarkClusterGVR).Get(ctx, discovery.From.ClusterID, metav1.GetOptions{}); apierrors.IsNotFound(err) {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "from must name a Hub of the network")
			return
		} else if err != nil {
			respondKubeError(c, "Cluster request failed", err)
			return
		}
	}
	network.Spec.Sites[index].Discovery = discovery
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&network)
	if err != nil {
		respondKubeError(c, "SiteNetwork update failed", err)
		return
	}
	classes, err := typedobject.List[stationv1alpha1.NodeClass](ctx, g.stationClient.Resource(stationidentity.NodeClassGVR), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "NodeClass request failed", err)
		return
	}
	updatedRaw, err := siteNetworks.Update(ctx, &unstructured.Unstructured{Object: obj}, metav1.UpdateOptions{})
	if apierrors.IsConflict(err) {
		respondError(c, http.StatusConflict, CodeResourceConflict, "the SiteNetwork changed meanwhile; reload and try again")
		return
	} else if err != nil {
		respondKubeError(c, "SiteNetwork update failed", err)
		return
	}
	updated, err := typedobject.Decode[stationv1alpha1.SiteNetwork](updatedRaw)
	if err != nil {
		respondKubeError(c, "SiteNetwork update failed", err)
		return
	}
	before, after := *cmp.Or(previous, &stationv1alpha1.SiteNetworkDiscovery{}), *cmp.Or(discovery, &stationv1alpha1.SiteNetworkDiscovery{})
	log.FromContext(ctx).WithName("audit").Info("site network discovery", "action", "update", "actor", c.GetString(authSubjectKey),
		"site", site, "beforeEnabled", before.Enabled, "beforeRanges", before.Ranges,
		"beforeIntervalSeconds", before.IntervalSeconds, "beforeFrom", discoverySourceString(before.From),
		"enabled", after.Enabled, "ranges", after.Ranges, "intervalSeconds", after.IntervalSeconds, "from", discoverySourceString(after.From),
		"resourceVersion", request.ResourceVersion, "newResourceVersion", updated.ResourceVersion)
	c.JSON(http.StatusOK, siteNetworkViewOf(&updated, classes))
}

func validateSiteDiscoveryMember(network *stationv1alpha1.SiteNetwork, from stationv1alpha1.SiteNetworkDiscoverySource) error {
	for _, node := range network.Spec.Nodes {
		if node.ClusterID == from.ClusterID && node.NodeName == from.NodeName && node.Role == "Hub" {
			return nil
		}
	}
	return fmt.Errorf("from must name a Hub of the network")
}

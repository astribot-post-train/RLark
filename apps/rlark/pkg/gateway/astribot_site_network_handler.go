package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

type siteNetworkView struct {
	ResourceVersion string                            `json:"resourceVersion"`
	Generation      int64                             `json:"generation"`
	Sites           []stationv1alpha1.SiteNetworkSite `json:"sites"`
	Members         []siteNetworkMember               `json:"members"`
	NodeClasses     []siteNetworkClass                `json:"nodeClasses"`
	Status          siteNetworkStatus                 `json:"status"`
}

type siteNetworkMember struct {
	ClusterID string `json:"clusterID"`
	NodeName  string `json:"nodeName"`
	Site      string `json:"site"`
	Role      string `json:"role,omitempty"`
	Address   string `json:"address,omitempty"`
}

// siteNetworkClass is a NodeClass discovery finds machines of and RLark can log in to: no other is listed.
type siteNetworkClass struct {
	Name                string   `json:"name"`
	HasAccess           bool     `json:"hasAccess"`
	HasDiscovery        bool     `json:"hasDiscovery"`
	EntryPort           int32    `json:"entryPort,omitempty"`
	HostKeyFingerprints []string `json:"hostKeyFingerprints"`
}

// siteNetworkStatus is the SiteNetwork's status without the documents of the nodes that have not enrolled.
type siteNetworkStatus struct {
	ObservedGeneration int64                     `json:"observedGeneration,omitempty"`
	Members            int32                     `json:"members,omitempty"`
	Unreachable        []string                  `json:"unreachable"`
	Declared           []siteNetworkDeclaredNode `json:"declared,omitempty"`
	Conditions         []metav1.Condition        `json:"conditions"`
}

type siteNetworkDeclaredNode struct {
	ClusterID  string `json:"clusterID"`
	NodeName   string `json:"nodeName"`
	ConfigHash string `json:"configHash"`
}

func siteNetworkViewOf(network *stationv1alpha1.SiteNetwork, classes []stationv1alpha1.NodeClass) siteNetworkView {
	return siteNetworkView{
		ResourceVersion: network.ResourceVersion,
		Generation:      network.Generation,
		Sites:           append([]stationv1alpha1.SiteNetworkSite{}, network.Spec.Sites...),
		Members:         siteNetworkMembersOf(&network.Spec),
		NodeClasses:     siteNetworkClassesOf(classes),
		Status:          siteNetworkStatusOf(&network.Status),
	}
}

func siteNetworkMembersOf(spec *stationv1alpha1.SiteNetworkSpec) []siteNetworkMember {
	clusterSites := map[string]string{}
	for _, site := range spec.Sites {
		for _, cluster := range site.Clusters {
			clusterSites[cluster] = site.Name
		}
	}
	members := []siteNetworkMember{}
	for _, node := range spec.Nodes {
		members = append(members, siteNetworkMember{ClusterID: node.ClusterID, NodeName: node.NodeName,
			Site: cmp.Or(node.Site, clusterSites[node.ClusterID]), Role: node.Role, Address: node.Address})
	}
	return members
}

func siteNetworkClassesOf(classes []stationv1alpha1.NodeClass) []siteNetworkClass {
	views := []siteNetworkClass{}
	for _, class := range classes {
		access, discovery := class.Spec.Access, class.Spec.Discovery
		if access == nil || discovery == nil {
			continue
		}
		views = append(views, siteNetworkClass{Name: class.Name, HasAccess: true, HasDiscovery: true, EntryPort: access.Entry.Port,
			HostKeyFingerprints: append([]string{}, discovery.HostKeyFingerprints...)})
	}
	return views
}

func siteNetworkStatusOf(status *stationv1alpha1.SiteNetworkStatus) siteNetworkStatus {
	view := siteNetworkStatus{
		ObservedGeneration: status.ObservedGeneration,
		Members:            status.Members,
		Unreachable:        append([]string{}, status.Unreachable...),
		Conditions:         append([]metav1.Condition{}, status.Conditions...),
	}
	for _, node := range status.Declared {
		view.Declared = append(view.Declared, siteNetworkDeclaredNode{
			ClusterID: node.ClusterID, NodeName: node.NodeName, ConfigHash: node.ConfigHash,
		})
	}
	return view
}

func (g *Gateway) handleGetSiteNetwork(c *gin.Context) {
	network, err := typedobject.Get[stationv1alpha1.SiteNetwork](c.Request.Context(), g.siteNetworks(), "default")
	if err != nil {
		respondKubeError(c, siteNetworkRequestFailed, err)
		return
	}
	classes, err := typedobject.List[stationv1alpha1.NodeClass](c.Request.Context(), g.nodeClasses(), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, nodeClassRequestFailed, err)
		return
	}
	c.JSON(http.StatusOK, siteNetworkViewOf(&network, classes))
}

// Messages more than one rule or handler answers with.
const (
	discoveryRangesRule      = "ranges must be 1 to 8 different IPv4 prefixes of /22 or smaller (/22 to /32)"
	discoveryFromRule        = "from must name a Hub of the network"
	siteNetworkRequestFailed = "SiteNetwork request failed"
	siteNetworkChanged       = "the SiteNetwork changed meanwhile; reload and try again"
	siteNetworkUpdateFailed  = "SiteNetwork update failed"
)

// checkSiteDiscovery refuses what the site cannot be searched with, and writes each range as its network.
func checkSiteDiscovery(discovery *stationv1alpha1.SiteNetworkDiscovery) *refuse.Refusal {
	if len(discovery.Ranges) < 1 || len(discovery.Ranges) > 8 {
		return refuse.Invalid(discoveryRangesRule)
	}
	for i, raw := range discovery.Ranges {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() < 22 {
			return refuse.Invalid(discoveryRangesRule)
		}
		network := prefix.Masked().String()
		if slices.Contains(discovery.Ranges[:i], network) {
			return refuse.Invalid(discoveryRangesRule)
		}
		discovery.Ranges[i] = network
	}
	if discovery.IntervalSeconds < 10 || discovery.IntervalSeconds > 3600 {
		return refuse.Invalid("intervalSeconds must be between 10 and 3600")
	}
	if len(discovery.SSHPorts) > 4 {
		return refuse.Invalid("sshPorts must have at most 4 ports")
	}
	for i, port := range discovery.SSHPorts {
		if port < 1 || port > 65535 || slices.Contains(discovery.SSHPorts[:i], port) {
			return refuse.Invalid("sshPorts must contain unique ports between 1 and 65535")
		}
	}
	return nil
}

type siteDiscoveryRequest struct {
	ResourceVersion string          `json:"resourceVersion"`
	Discovery       json.RawMessage `json:"discovery"`
}

// settings are the discovery asked for the site: nil (null) takes the site's discovery away. enabled is required,
// intervalSeconds is 30 unless given, and networkWithDiscovery judges from.
func (r siteDiscoveryRequest) settings(site string) (*stationv1alpha1.SiteNetworkDiscovery, *refuse.Refusal) {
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
	var value struct {
		Enabled             *bool                                      `json:"enabled"`
		Ranges              []string                                   `json:"ranges"`
		IntervalSeconds     *int32                                     `json:"intervalSeconds"`
		From                stationv1alpha1.SiteNetworkDiscoverySource `json:"from"`
		IncludeUnclassified bool                                       `json:"includeUnclassified,omitempty"`
		SSHPorts            []int32                                    `json:"sshPorts,omitempty"`
	}
	decoder := json.NewDecoder(bytes.NewReader(r.Discovery))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return nil, refuse.New(http.StatusBadRequest, CodeInvalidRequestBody, "the request must be one JSON object of the documented fields")
	}
	if value.Enabled == nil {
		return nil, refuse.Invalid("discovery.enabled is required")
	}
	discovery := &stationv1alpha1.SiteNetworkDiscovery{
		Enabled: *value.Enabled, Ranges: value.Ranges, IntervalSeconds: *cmp.Or(value.IntervalSeconds, new(int32(30))),
		From: value.From, IncludeUnclassified: value.IncludeUnclassified, SSHPorts: value.SSHPorts,
	}
	return discovery, checkSiteDiscovery(discovery)
}

// handleUpdateSiteDiscovery answers PUT /api/v1/station/site-network/sites/:site/discovery: the site's discovery
// settings, written on the version of the SiteNetwork the caller read. from must be a Hub of the network.
func (g *Gateway) handleUpdateSiteDiscovery(c *gin.Context) {
	var request siteDiscoveryRequest
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	site := c.Param("site")
	discovery, refused := request.settings(site)
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	ctx := c.Request.Context()
	network, previous, refused := g.networkWithDiscovery(ctx, request.ResourceVersion, site, discovery)
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	classes, err := typedobject.List[stationv1alpha1.NodeClass](ctx, g.nodeClasses(), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, nodeClassRequestFailed, err)
		return
	}
	updated, refused := g.writeSiteNetwork(ctx, network)
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	log.FromContext(ctx).WithName("audit").WithValues("action", "update", "actor", c.GetString(authSubjectKey), "site", site).
		WithValues(discoveryChange(previous, discovery)...).
		Info("site network discovery", "resourceVersion", request.ResourceVersion, "newResourceVersion", updated.ResourceVersion)
	c.JSON(http.StatusOK, siteNetworkViewOf(&updated, classes))
}

// discoveryChange is what the audit log says of a site's discovery before and after; one that is not there is empty.
func discoveryChange(previous, discovery *stationv1alpha1.SiteNetworkDiscovery) []any {
	none := &stationv1alpha1.SiteNetworkDiscovery{}
	before, after := cmp.Or(previous, none), cmp.Or(discovery, none)
	return []any{
		"beforeEnabled", before.Enabled, "beforeRanges", before.Ranges,
		"beforeIntervalSeconds", before.IntervalSeconds, "beforeFrom", discoverySourceString(before.From),
		"enabled", after.Enabled, "ranges", after.Ranges,
		"intervalSeconds", after.IntervalSeconds, "from", discoverySourceString(after.From),
	}
}

func discoverySourceString(from stationv1alpha1.SiteNetworkDiscoverySource) string {
	if from == (stationv1alpha1.SiteNetworkDiscoverySource{}) {
		return ""
	}
	return from.ClusterID + "/" + from.NodeName
}

// networkWithDiscovery is the SiteNetwork of the version the caller read with the site's discovery changed, not yet
// written, and what the discovery was.
func (g *Gateway) networkWithDiscovery(
	ctx context.Context, version, site string, discovery *stationv1alpha1.SiteNetworkDiscovery,
) (*stationv1alpha1.SiteNetwork, *stationv1alpha1.SiteNetworkDiscovery, *refuse.Refusal) {
	network, err := typedobject.Get[stationv1alpha1.SiteNetwork](ctx, g.siteNetworks(), "default")
	if err != nil {
		return nil, nil, refuseKubeError(siteNetworkRequestFailed, err)
	}
	if network.ResourceVersion != version {
		return nil, nil, refuse.Conflict(siteNetworkChanged)
	}
	entry, refused := siteIn(&network, site)
	if refused != nil {
		return nil, nil, refused
	}
	if discovery != nil {
		if refused := g.discoverySourceRefusal(ctx, &network.Spec, discovery.From); refused != nil {
			return nil, nil, refused
		}
	}
	previous := entry.Discovery
	entry.Discovery = discovery
	return &network, previous, nil
}

// siteIn is the network's site of the name, in place.
func siteIn(network *stationv1alpha1.SiteNetwork, name string) (*stationv1alpha1.SiteNetworkSite, *refuse.Refusal) {
	index := slices.IndexFunc(network.Spec.Sites, func(site stationv1alpha1.SiteNetworkSite) bool { return site.Name == name })
	if index < 0 {
		return nil, refuse.New(http.StatusNotFound, "", "site not found")
	}
	return &network.Spec.Sites[index], nil
}

// discoverySourceRefusal is why the site is not searched from this node; nil when it is a Hub of a cluster there is.
func (g *Gateway) discoverySourceRefusal(
	ctx context.Context, network *stationv1alpha1.SiteNetworkSpec, from stationv1alpha1.SiteNetworkDiscoverySource,
) *refuse.Refusal {
	isSource := func(node stationv1alpha1.SiteNetworkNode) bool {
		return node.ClusterID == from.ClusterID && node.NodeName == from.NodeName && node.Role == "Hub"
	}
	if !slices.ContainsFunc(network.Nodes, isSource) {
		return refuse.Invalid(discoveryFromRule)
	}
	_, err := g.clusters().Get(ctx, from.ClusterID, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return refuse.Invalid(discoveryFromRule)
	}
	if err != nil {
		return refuseKubeError("Cluster request failed", err)
	}
	return nil
}

func (g *Gateway) writeSiteNetwork(ctx context.Context, network *stationv1alpha1.SiteNetwork) (stationv1alpha1.SiteNetwork, *refuse.Refusal) {
	updated, err := typedobject.Update(ctx, g.siteNetworks(), network)
	if apierrors.IsConflict(err) {
		return updated, refuse.Conflict(siteNetworkChanged)
	}
	if err != nil {
		return updated, refuseKubeError(siteNetworkUpdateFailed, err)
	}
	return updated, nil
}

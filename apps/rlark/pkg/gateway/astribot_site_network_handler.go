package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// siteNetworks holds the one SiteNetwork, "default".
func (g *Gateway) siteNetworks() dynamic.ResourceInterface {
	return g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(machineNamespace)
}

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
		view.Declared = append(view.Declared, siteNetworkDeclaredNode{ClusterID: node.ClusterID, NodeName: node.NodeName, ConfigHash: node.ConfigHash})
	}
	return view
}

func (g *Gateway) handleGetSiteNetwork(c *gin.Context) {
	network, err := getTyped[stationv1alpha1.SiteNetwork](c.Request.Context(), g.siteNetworks(), "default")
	if err != nil {
		respondKubeError(c, "SiteNetwork request failed", err)
		return
	}
	classes, err := listTyped[stationv1alpha1.NodeClass](c.Request.Context(), g.stationClient.Resource(stationidentity.NodeClassGVR), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "NodeClass request failed", err)
		return
	}
	c.JSON(http.StatusOK, siteNetworkViewOf(&network, classes))
}

// Messages more than one rule or handler answers with.
const (
	discoveryRangesRule     = "ranges must be 1 to 8 different IPv4 prefixes of /22 or smaller (/22 to /32)"
	discoveryFromRule       = "from must name a Hub of the network"
	siteNetworkChanged      = "the SiteNetwork changed meanwhile; reload and try again"
	siteNetworkUpdateFailed = "SiteNetwork update failed"
)

type updateSiteDiscoveryRequest struct {
	ResourceVersion string          `json:"resourceVersion"`
	Discovery       json.RawMessage `json:"discovery"`
}

// checkSiteDiscovery refuses what the site cannot be searched with, and writes each range as its network.
func checkSiteDiscovery(discovery *stationv1alpha1.SiteNetworkDiscovery) error {
	if len(discovery.Ranges) < 1 || len(discovery.Ranges) > 8 {
		return errors.New(discoveryRangesRule)
	}
	for i, raw := range discovery.Ranges {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || !prefix.Addr().Is4() || prefix.Bits() < 22 {
			return errors.New(discoveryRangesRule)
		}
		network := prefix.Masked().String()
		if slices.Contains(discovery.Ranges[:i], network) {
			return errors.New(discoveryRangesRule)
		}
		discovery.Ranges[i] = network
	}
	if discovery.IntervalSeconds < 10 || discovery.IntervalSeconds > 3600 {
		return errors.New("intervalSeconds must be between 10 and 3600")
	}
	from := discovery.From
	if from.ClusterID == "" || len(from.ClusterID) > 128 || from.NodeName == "" || len(from.NodeName) > 253 {
		return errors.New(discoveryFromRule)
	}
	if len(discovery.SSHPorts) > 4 {
		return errors.New("sshPorts must have at most 4 ports")
	}
	for i, port := range discovery.SSHPorts {
		if port < 1 || port > 65535 || slices.Contains(discovery.SSHPorts[:i], port) {
			return errors.New("sshPorts must contain unique ports between 1 and 65535")
		}
	}
	return nil
}

// decodeSiteDiscovery reads a request's discovery: nil (null) takes the site's discovery away. enabled and from are
// required, intervalSeconds is 30 unless given.
func decodeSiteDiscovery(raw json.RawMessage) (*stationv1alpha1.SiteNetworkDiscovery, *stationRefusal) {
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, nil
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
		return nil, &stationRefusal{status: http.StatusBadRequest, code: CodeInvalidRequestBody, message: "the request must be one JSON object of the documented fields"}
	}
	if value.Enabled == nil {
		return nil, refuseInvalid("discovery.enabled is required")
	}
	if value.From == nil {
		return nil, refuseInvalid(discoveryFromRule)
	}
	discovery := &stationv1alpha1.SiteNetworkDiscovery{Enabled: *value.Enabled, Ranges: value.Ranges, IntervalSeconds: *cmp.Or(value.IntervalSeconds, new(int32(30))),
		From: *value.From, IncludeUnclassified: value.IncludeUnclassified, SSHPorts: value.SSHPorts}
	if err := checkSiteDiscovery(discovery); err != nil {
		return nil, refuseInvalid(err.Error())
	}
	return discovery, nil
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
	discovery, refused := decodeSiteDiscovery(request.Discovery)
	if refused != nil {
		refused.answer(c)
		return
	}
	ctx := c.Request.Context()
	network, previous, refused := g.networkWithDiscovery(ctx, request.ResourceVersion, site, discovery)
	if refused != nil {
		refused.answer(c)
		return
	}
	classes, err := listTyped[stationv1alpha1.NodeClass](ctx, g.stationClient.Resource(stationidentity.NodeClassGVR), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "NodeClass request failed", err)
		return
	}
	updated, refused := g.writeSiteNetwork(ctx, network)
	if refused != nil {
		refused.answer(c)
		return
	}
	before, after := *cmp.Or(previous, &stationv1alpha1.SiteNetworkDiscovery{}), *cmp.Or(discovery, &stationv1alpha1.SiteNetworkDiscovery{})
	log.FromContext(ctx).WithName("audit").Info("site network discovery", "action", "update", "actor", c.GetString(authSubjectKey),
		"site", site, "beforeEnabled", before.Enabled, "beforeRanges", before.Ranges,
		"beforeIntervalSeconds", before.IntervalSeconds, "beforeFrom", discoverySourceString(before.From),
		"enabled", after.Enabled, "ranges", after.Ranges, "intervalSeconds", after.IntervalSeconds, "from", discoverySourceString(after.From),
		"resourceVersion", request.ResourceVersion, "newResourceVersion", updated.ResourceVersion)
	c.JSON(http.StatusOK, siteNetworkViewOf(updated, classes))
}

func discoverySourceString(from stationv1alpha1.SiteNetworkDiscoverySource) string {
	if from == (stationv1alpha1.SiteNetworkDiscoverySource{}) {
		return ""
	}
	return from.ClusterID + "/" + from.NodeName
}

// networkWithDiscovery is the SiteNetwork of the version the caller read with the site's discovery changed, not yet
// written, and what the discovery was.
func (g *Gateway) networkWithDiscovery(ctx context.Context, version, site string, discovery *stationv1alpha1.SiteNetworkDiscovery) (*stationv1alpha1.SiteNetwork, *stationv1alpha1.SiteNetworkDiscovery, *stationRefusal) {
	network, err := getTyped[stationv1alpha1.SiteNetwork](ctx, g.siteNetworks(), "default")
	if err != nil {
		return nil, nil, refuseKubeError("SiteNetwork request failed", err)
	}
	if network.ResourceVersion != version {
		return nil, nil, refuseConflict(siteNetworkChanged)
	}
	index := slices.IndexFunc(network.Spec.Sites, func(entry stationv1alpha1.SiteNetworkSite) bool { return entry.Name == site })
	if index < 0 {
		return nil, nil, &stationRefusal{status: http.StatusNotFound, code: CodeResourceNotFound, message: "site not found"}
	}
	if discovery != nil {
		fromHub := slices.ContainsFunc(network.Spec.Nodes, func(node stationv1alpha1.SiteNetworkNode) bool {
			return node.ClusterID == discovery.From.ClusterID && node.NodeName == discovery.From.NodeName && node.Role == "Hub"
		})
		if !fromHub {
			return nil, nil, refuseInvalid(discoveryFromRule)
		}
		_, err := g.stationClient.Resource(stationClusterGVR).Get(ctx, discovery.From.ClusterID, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return nil, nil, refuseInvalid(discoveryFromRule)
		}
		if err != nil {
			return nil, nil, refuseKubeError("Cluster request failed", err)
		}
	}
	previous := network.Spec.Sites[index].Discovery
	network.Spec.Sites[index].Discovery = discovery
	return &network, previous, nil
}

func (g *Gateway) writeSiteNetwork(ctx context.Context, network *stationv1alpha1.SiteNetwork) (*stationv1alpha1.SiteNetwork, *stationRefusal) {
	object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(network)
	if err != nil {
		return nil, refuseKubeError(siteNetworkUpdateFailed, err)
	}
	written, err := g.siteNetworks().Update(ctx, &unstructured.Unstructured{Object: object}, metav1.UpdateOptions{})
	if apierrors.IsConflict(err) {
		return nil, refuseConflict(siteNetworkChanged)
	}
	if err != nil {
		return nil, refuseKubeError(siteNetworkUpdateFailed, err)
	}
	updated, err := fromUnstructured[stationv1alpha1.SiteNetwork](written)
	if err != nil {
		return nil, refuseKubeError(siteNetworkUpdateFailed, err)
	}
	return &updated, nil
}

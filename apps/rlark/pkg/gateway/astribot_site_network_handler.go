package gateway

import (
	"cmp"
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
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

// siteNetworkMembersOf puts a cluster that two sites list in the last of them, as station-controller does.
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
		views = append(views, siteNetworkClass{Name: class.Name, EntryPort: access.Entry.Port,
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
	_, network, refused := g.siteNetwork(c.Request.Context())
	if answerRefusal(c, refused) {
		return
	}
	classes, err := typedobject.List[stationv1alpha1.NodeClass](c.Request.Context(), g.nodeClasses(), metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, refuse.NodeClassRequestFailed, err)
		return
	}
	c.JSON(http.StatusOK, siteNetworkViewOf(network, classes))
}

const siteNetworkChanged = "the SiteNetwork changed meanwhile; reload and try again"

// siteNetwork reads the one SiteNetwork, as it is stored and as its type.
func (g *Gateway) siteNetwork(ctx context.Context) (*unstructured.Unstructured, *stationv1alpha1.SiteNetwork, *refuse.Refusal) {
	stored, err := g.siteNetworks().Get(ctx, "default", metav1.GetOptions{})
	if err != nil {
		return nil, nil, refuseKubeError("SiteNetwork request failed", err)
	}
	network, err := typedobject.Decode[stationv1alpha1.SiteNetwork](stored)
	if err != nil {
		return nil, nil, refuseKubeError("SiteNetwork request failed", err)
	}
	return stored, &network, nil
}

// siteNetworkWriteRefusal is why the SiteNetwork was not written, nil when it was.
func siteNetworkWriteRefusal(err error) *refuse.Refusal {
	if refused := refuse.Write(err, siteNetworkChanged); refused != nil || err == nil {
		return refused
	}
	return refuseKubeError("SiteNetwork update failed", err)
}

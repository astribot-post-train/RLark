// Package sitenetwork shows an administrator the network between the sites.
package sitenetwork

import (
	"cmp"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// View is the SiteNetwork without its pool, names and the nodes' documents.
type View struct {
	ResourceVersion string                            `json:"resourceVersion"`
	Generation      int64                             `json:"generation"`
	Sites           []stationv1alpha1.SiteNetworkSite `json:"sites"`
	Members         []member                          `json:"members"`
	NodeClasses     []class                           `json:"nodeClasses"`
	Status          status                            `json:"status"`
}

type member struct {
	ClusterID string `json:"clusterID"`
	NodeName  string `json:"nodeName"`
	Site      string `json:"site"`
	Role      string `json:"role,omitempty"`
	Address   string `json:"address,omitempty"`
}

// class is a NodeClass discovery finds machines of and RLark can log in to: no other is listed.
type class struct {
	Name                string   `json:"name"`
	EntryPort           int32    `json:"entryPort,omitempty"`
	HostKeyFingerprints []string `json:"hostKeyFingerprints"`
}

// status is the SiteNetwork's status without the documents of the nodes that have not enrolled.
type status struct {
	ObservedGeneration int64              `json:"observedGeneration,omitempty"`
	Members            int32              `json:"members,omitempty"`
	Unreachable        []string           `json:"unreachable"`
	Declared           []declaredNode     `json:"declared,omitempty"`
	Conditions         []metav1.Condition `json:"conditions"`
}

type declaredNode struct {
	ClusterID  string `json:"clusterID"`
	NodeName   string `json:"nodeName"`
	ConfigHash string `json:"configHash"`
}

func ViewOf(network *stationv1alpha1.SiteNetwork, classes []stationv1alpha1.NodeClass) View {
	return View{
		ResourceVersion: network.ResourceVersion,
		Generation:      network.Generation,
		Sites:           append([]stationv1alpha1.SiteNetworkSite{}, network.Spec.Sites...),
		Members:         membersOf(&network.Spec),
		NodeClasses:     classesOf(classes),
		Status:          statusOf(&network.Status),
	}
}

func membersOf(spec *stationv1alpha1.SiteNetworkSpec) []member {
	siteOfCluster := spec.SiteOfCluster()
	members := []member{}
	for _, node := range spec.Nodes {
		members = append(members, member{ClusterID: node.ClusterID, NodeName: node.NodeName,
			Site: cmp.Or(node.Site, siteOfCluster[node.ClusterID]), Role: node.Role, Address: node.Address})
	}
	return members
}

func classesOf(classes []stationv1alpha1.NodeClass) []class {
	views := []class{}
	for _, declared := range classes {
		access, discovery := declared.Spec.Access, declared.Spec.Discovery
		if access == nil || discovery == nil {
			continue
		}
		views = append(views, class{Name: declared.Name, EntryPort: access.Entry.Port,
			HostKeyFingerprints: append([]string{}, discovery.HostKeyFingerprints...)})
	}
	return views
}

func statusOf(reported *stationv1alpha1.SiteNetworkStatus) status {
	view := status{
		ObservedGeneration: reported.ObservedGeneration,
		Members:            reported.Members,
		Unreachable:        append([]string{}, reported.Unreachable...),
		Conditions:         append([]metav1.Condition{}, reported.Conditions...),
	}
	for _, node := range reported.Declared {
		view.Declared = append(view.Declared, declaredNode{
			ClusterID: node.ClusterID, NodeName: node.NodeName, ConfigHash: node.ConfigHash,
		})
	}
	return view
}

package sitenetwork

import (
	"testing"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// A cluster on its way from one site to another is listed in both; station-controller places its nodes in the last.
func TestMembersOfClusterInTwoSites(t *testing.T) {
	members := membersOf(&stationv1alpha1.SiteNetworkSpec{
		Sites: []stationv1alpha1.SiteNetworkSite{{Name: "old", Clusters: []string{"cluster-a"}}, {Name: "new", Clusters: []string{"cluster-a"}}},
		Nodes: []stationv1alpha1.SiteNetworkNode{{ClusterID: "cluster-a", NodeName: "hub-a"}},
	})
	if members[0].Site != "new" {
		t.Fatalf("site = %q, want new", members[0].Site)
	}
}

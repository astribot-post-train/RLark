package network

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

const (
	keyDev   = "DwjZS7W8Yab4SZN62rtBuvKzrzWwoa6nHwObl1Ck2XM="
	keyCloud = "ixGRrgUmo9UMpnCg00v3DPbRT2NEqvmm6eI/lfzpEEc="
	keyRobot = "YxGnfRDiE+94DLi/fCMeVe3zl73UTudA9apw8/BWjXs="
	keyTrain = "5Go4sNJOoyAwxL5PXdMYnVHRJJQWkNzdBRUKDWzDzS0="
	key3090  = "Rpk1Y6lpJXIGOdNcgLMYs0J6mBG+67d85HVJs+upaR4="
	keyDesk  = "uaC5QIh01DyQvTqCObM2dl4hcMIedM5lPYIhkrcQjQQ="
)

// liveTopology is the site of 2026-11-12 16:10 (six nodes) written as a declaration.
func liveTopology() (Topology, []Member) {
	topology := Topology{
		Pool: "10.254.240.0/24", MTU: 1380, Interface: "st-wg0", ListenPort: 51820, KeepaliveSeconds: 25,
		Sites: []Site{{Name: "office", Mesh: true}, {Name: "lab", Reaches: []string{"office"}}, {Name: "ksyun"}},
	}
	members := []Member{
		{ID: "rlark-local-dev-gpu/cailiang", Site: "office", Role: RoleHub, PublicKey: keyDev, Address: "10.254.240.1",
			Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "10.11.14.128:51820", Scope: ScopeSite}},
			Advertise: []v1alpha1.SiteNetworkAdvertisement{{CIDR: "10.11.5.12/32", Sites: []string{"ksyun"}}}},
		{ID: "rlark-ksyun-gpu/10-0-2-57", Site: "ksyun", Role: RoleHub, PublicKey: keyCloud, Address: "10.254.240.2", NodeAddress: "10.0.2.57",
			Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "36.103.180.169:51820", Scope: ScopePublic}},
			Advertise: []v1alpha1.SiteNetworkAdvertisement{{CIDR: "172.27.0.0/24", Sites: []string{"office"}}}},
		{ID: "rlark-robot-s1u-01/s1u-01-x86", Site: "lab", Role: RoleLeaf, PublicKey: keyRobot, Address: "10.254.240.3",
			Uplink: &v1alpha1.SiteNetworkUplink{Gateway: "192.168.0.11"}},
		{ID: "rlark-ksyun-gpu/10-0-2-196", Site: "ksyun", Role: RoleHub, PublicKey: keyTrain, Address: "10.254.240.4", NodeAddress: "10.0.2.196",
			Interface: "st-hub0", ListenPort: 51821,
			Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "36.103.180.169:51821", Scope: ScopePublic}},
			Advertise: []v1alpha1.SiteNetworkAdvertisement{{CIDR: "172.27.1.0/24", Sites: []string{"office"}}}},
		{ID: "rlark-local-dev-gpu/alexfu", Site: "office", Role: RoleHub, PublicKey: key3090, Address: "10.254.240.5",
			Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "10.11.13.192:51820", Scope: ScopeSite}}},
		{ID: "rlark-local-dev-gpu/wendychen", Site: "office", Role: RoleHub, PublicKey: keyDesk, Address: "10.254.240.6",
			Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "10.11.14.135:51820", Scope: ScopeSite}}},
	}
	return topology, members
}

// collectionSite is the full site over the public internet: 96 robots behind
// their own NAT, one workstation that relays between them, three cloud nodes.
func collectionSite(robots int) (Topology, []Member) {
	topology := Topology{
		Pool: "10.254.240.0/22", MTU: 1380, Interface: "st-wg0", ListenPort: 51820, KeepaliveSeconds: 25,
		Sites: []Site{{Name: "collection"}, {Name: "ksyun"}},
	}
	members := []Member{{
		ID: "site/workstation", Site: "collection", Role: RoleHub, Relay: true, PublicKey: "workstation", Address: "10.254.240.1",
		Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "10.20.0.1:51820", Scope: ScopeSite}},
	}}
	for i := 0; i < 3; i++ {
		members = append(members, Member{
			ID: fmt.Sprintf("ksyun/h100-%d", i), Site: "ksyun", Role: RoleHub, PublicKey: fmt.Sprintf("cloud-%d", i),
			Address: fmt.Sprintf("10.254.240.%d", 2+i), NodeAddress: fmt.Sprintf("10.0.2.%d", 10+i),
			Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: fmt.Sprintf("36.103.180.169:%d", 51820+i), Scope: ScopePublic}},
		})
	}
	for i := 0; i < robots; i++ {
		members = append(members, Member{
			ID: fmt.Sprintf("robots/s1u-%02d-x86", i+1), Site: "collection", Role: RoleLeaf, PublicKey: fmt.Sprintf("robot-%02d", i+1),
			Address: fmt.Sprintf("10.254.241.%d", i+1),
			Uplink:  &v1alpha1.SiteNetworkUplink{Gateway: "192.168.0.11"},
		})
	}
	return topology, members
}

func TestComputeCollectionSite(t *testing.T) {
	topology, members := collectionSite(96)
	result, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Problems) != 0 || len(result.Unreachable) != 0 {
		t.Fatalf("problems %v, unreachable %v", result.Problems, result.Unreachable[:min(5, len(result.Unreachable))])
	}
	links, largest := 0, 0
	for id, config := range result.Configs {
		links += len(config.Peers)
		data, _ := json.Marshal(config)
		largest = max(largest, len(data))
		want := map[string]int{"site/workstation": 99, "ksyun/h100-0": 97}[id]
		if want == 0 {
			want = 4
			if config.Interface == "" {
				t.Fatal("empty interface")
			}
		}
		if id == "ksyun/h100-1" || id == "ksyun/h100-2" {
			want = 97
		}
		if len(config.Peers) != want {
			t.Errorf("%s has %d peers, want %d", id, len(config.Peers), want)
		}
	}
	// 96 robots x (workstation + 3 cloud) + workstation x 3 cloud; a full mesh
	// of the same 100 nodes would be 4950.
	if links/2 != 387 {
		t.Errorf("%d tunnels, want 387", links/2)
	}
	if largest > 16*1024 {
		t.Errorf("largest configuration is %d bytes", largest)
	}
	robot := result.Configs["robots/s1u-01-x86"]
	if robot.Peers[0].AllowedIPs[1] != "10.254.240.0/22" || len(robot.UplinkRoutes) != 2 {
		t.Errorf("robot does not relay through the workstation: %+v", robot)
	}
}

func TestComputeReportsUnreachablePairs(t *testing.T) {
	topology, members := collectionSite(2)
	members[0].Relay = false
	result, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"robots/s1u-01-x86 -> robots/s1u-02-x86", "robots/s1u-02-x86 -> robots/s1u-01-x86"}
	if !reflect.DeepEqual(result.Unreachable, want) {
		t.Fatalf("unreachable %v, want %v", result.Unreachable, want)
	}
}

func TestComputeSkipsInvalidMembers(t *testing.T) {
	topology, members := liveTopology()
	members[4].PublicKey = keyDev
	members[2].Address = "10.254.241.3"
	members = append(members, Member{ID: "x/leaf-with-endpoint", Site: "lab", Role: RoleLeaf, PublicKey: "k", Address: "10.254.240.9",
		Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "1.2.3.4:5", Scope: ScopePublic}}})
	result, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"rlark-local-dev-gpu/alexfu", "rlark-robot-s1u-01/s1u-01-x86", "x/leaf-with-endpoint"} {
		if _, ok := result.Configs[id]; ok || len(result.Problems[id]) == 0 {
			t.Errorf("%s was not skipped with a problem: %v", id, result.Problems[id])
		}
	}
	if len(result.Configs["rlark-local-dev-gpu/cailiang"].Peers) != 3 {
		t.Errorf("valid members must still be configured: %+v", result.Configs["rlark-local-dev-gpu/cailiang"])
	}
}

func TestAPrefixThatCannotBeAdvertisedIsLeftOutAndSaidOnce(t *testing.T) {
	topology, members := liveTopology()
	members[0].Advertise = append(members[0].Advertise,
		v1alpha1.SiteNetworkAdvertisement{CIDR: "0.0.0.0/0", Sites: []string{"lab"}, Forward: true},
		v1alpha1.SiteNetworkAdvertisement{CIDR: "0.0.0.0/0", Sites: []string{"ksyun"}, Forward: true})
	result, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	id := "rlark-local-dev-gpu/cailiang"
	if problems := result.Problems[id]; len(problems) != 1 || !strings.Contains(problems[0], "0.0.0.0/0") || result.Configs[id].Forwards != nil {
		t.Fatalf("problems %v, forwards %+v", problems, result.Configs[id].Forwards)
	}
	cloud := result.Configs["rlark-ksyun-gpu/10-0-2-57"].Routes
	if slices.Contains(cloud, "0.0.0.0/0") || !slices.Contains(cloud, "10.11.5.12/32") {
		t.Fatalf("the cloud node's routes: %v", cloud)
	}
}

func TestComputeDropsPrefixThatHidesAnEndpoint(t *testing.T) {
	topology, members := liveTopology()
	members[0].Advertise = append(members[0].Advertise, v1alpha1.SiteNetworkAdvertisement{CIDR: "10.11.12.0/22"})
	result, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	robot := result.Configs["rlark-robot-s1u-01/s1u-01-x86"]
	if slices.Contains(robot.Routes, "10.11.12.0/22") || len(result.Problems["rlark-robot-s1u-01/s1u-01-x86"]) != 1 {
		t.Fatalf("the robot dials 10.11.14.128 and must not route it into the tunnel: %v %v", robot.Routes, result.Problems)
	}
	if !slices.Contains(result.Configs["rlark-ksyun-gpu/10-0-2-57"].Routes, "10.11.12.0/22") {
		t.Fatal("a node that does not dial into the prefix keeps it")
	}
}

func TestAllocate(t *testing.T) {
	for _, test := range []struct {
		pool  string
		taken []string
		want  string
	}{
		{"10.254.240.0/24", nil, "10.254.240.1"},
		{"10.254.240.0/24", []string{"10.254.240.1", "10.254.240.2", "10.254.240.3", "10.254.240.5"}, "10.254.240.4"},
		{"10.254.240.0/30", []string{"10.254.240.1"}, "10.254.240.2"},
	} {
		got, err := Allocate(test.pool, test.taken)
		if err != nil || got != test.want {
			t.Errorf("Allocate(%s, %v) = %s, %v; want %s", test.pool, test.taken, got, err, test.want)
		}
	}
	if _, err := Allocate("10.254.240.0/30", []string{"10.254.240.1", "10.254.240.2"}); err == nil {
		t.Error("an exhausted pool must fail")
	}
}

// The document Compute emits is the one station-gateway parses. The same file
// is read by astribot/station-gateway's TestParsesComputedDocument, so the
// two modules cannot drift apart. Regenerate with UPDATE_GOLDEN=1.
func TestComputedDocumentIsTheGatewayContract(t *testing.T) {
	topology, members := liveTopology()
	result, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(result.Configs["rlark-robot-s1u-01/s1u-01-x86"])
	if err != nil {
		t.Fatal(err)
	}
	const golden = "../../station-gateway/testdata/computed-s1u-01-x86.json"
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, got, 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil || string(want) != string(got) {
		t.Fatalf("computed document differs from %s (%v):\n%s", golden, err, got)
	}
}

func TestNamesReachEveryMemberAndASitesOwnItsMembers(t *testing.T) {
	everywhere := []v1alpha1.SiteNetworkName{{Name: "cp.robots.rlark.internal", Address: "10.254.240.5"}}
	lab := []v1alpha1.SiteNetworkName{{Name: "registry.rlark.internal", Address: "10.11.14.128"}}
	topology := Topology{Pool: "10.254.240.0/24", MTU: 1380, Interface: "st-wg0", ListenPort: 51820, KeepaliveSeconds: 25, Names: everywhere, Sites: []Site{{Name: "lab", Names: lab}, {Name: "cloud"}}}
	result, err := Compute(topology, []Member{
		{ID: "robots/workstation", Site: "lab", Role: RoleHub, PublicKey: "a", Address: "10.254.240.5", Relay: true, Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "192.168.31.55:51820", Scope: ScopeSite}}},
		{ID: "robots/robot", Site: "lab", Role: RoleLeaf, PublicKey: "b", Address: "10.254.240.7"},
		{ID: "cloud/gpu", Site: "cloud", Role: RoleHub, PublicKey: "c", Address: "10.254.240.2", Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "1.2.3.4:51820", Scope: ScopePublic}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	both := []HostName{HostName(everywhere[0]), HostName(lab[0])}
	if !reflect.DeepEqual(result.Configs["robots/robot"].Names, both) || !reflect.DeepEqual(result.Configs["robots/workstation"].Names, both) || !reflect.DeepEqual(result.Configs["cloud/gpu"].Names, both[:1]) {
		t.Fatalf("names: %+v", result.Configs)
	}
}

// A site declares the uplink of its leaves once: every leaf that has none of
// its own gets it, without a source (the leaf dials from its own address in
// the gateway's network), and a hub of the site does not.
func TestLeavesOfASiteShareItsUplink(t *testing.T) {
	topology, members := liveTopology()
	topology.Sites[1].LeafUplink = &v1alpha1.SiteNetworkUplink{Gateway: "192.168.0.11"}
	members[2].Uplink = nil
	members = append(members,
		Member{ID: "rlark-robot-s1u-01/s1u-02-x86", Site: "lab", Role: RoleLeaf, PublicKey: strings.Repeat("E", 43) + "=", Address: "10.254.240.7"},
		Member{ID: "rlark-robot-s1u-01/own", Site: "lab", Role: RoleLeaf, PublicKey: strings.Repeat("F", 43) + "=", Address: "10.254.240.8",
			Uplink: &v1alpha1.SiteNetworkUplink{Gateway: "10.9.9.1"}},
		Member{ID: "rlark-robot-s1u-01/hub", Site: "lab", Role: RoleHub, PublicKey: strings.Repeat("G", 43) + "=", Address: "10.254.240.9",
			Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "10.11.13.200:51820", Scope: ScopeSite}}})
	result, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"rlark-robot-s1u-01/s1u-01-x86", "rlark-robot-s1u-01/s1u-02-x86"} {
		routes := result.Configs[id].UplinkRoutes
		if len(routes) == 0 || len(result.Problems[id]) != 0 {
			t.Fatalf("%s: routes %+v problems %v", id, routes, result.Problems[id])
		}
		for _, r := range routes {
			if r.Gateway != "192.168.0.11" {
				t.Fatalf("%s: %+v", id, r)
			}
		}
	}
	if own := result.Configs["rlark-robot-s1u-01/own"].UplinkRoutes; len(own) == 0 || own[0].Gateway != "10.9.9.1" {
		t.Fatalf("a leaf's own uplink: %+v, problems %v", own, result.Problems["rlark-robot-s1u-01/own"])
	}
	if hub := result.Configs["rlark-robot-s1u-01/hub"].UplinkRoutes; len(hub) != 0 {
		t.Fatalf("a hub took the leaves' uplink: %+v", hub)
	}
}

// A node behind an uplink reaches its site's name servers through it: each
// gets a route like a dialled endpoint, once when it is also an endpoint.
func TestUplinkRoutesReachTheSiteNameServers(t *testing.T) {
	topology, members := liveTopology()
	before, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	id := "rlark-robot-s1u-01/s1u-01-x86"
	endpoints := before.Configs[id].UplinkRoutes
	dialled := strings.TrimSuffix(endpoints[0].Destination, "/32")
	topology.Sites[1].DNS = []string{"10.11.2.10", dialled, "10.11.2.20"}
	after, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]UplinkRoute{}, endpoints...),
		UplinkRoute{Destination: "10.11.2.10/32", Gateway: "192.168.0.11"},
		UplinkRoute{Destination: "10.11.2.20/32", Gateway: "192.168.0.11"})
	if got := after.Configs[id].UplinkRoutes; !reflect.DeepEqual(got, want) {
		t.Fatalf("uplink routes %+v, want %+v", got, want)
	}
}

// A site names the hub that relays for its leaves. Changing it changes, in a
// leaf's configuration, which peer carries the pool, and nothing else: the
// leaf's own sessions with the hubs it dials stay.
func TestASiteNamesItsRelay(t *testing.T) {
	topology := Topology{Pool: "10.254.240.0/24", MTU: 1380, Interface: "st-wg0", ListenPort: 51820, KeepaliveSeconds: 25, Sites: []Site{{Name: "field", Mesh: true}}}
	members := []Member{
		{ID: "robots/old", Site: "field", Role: RoleHub, Relay: true, PublicKey: "a", Address: "10.254.240.5", Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "192.168.31.55:51820", Scope: ScopeSite}}},
		{ID: "robots/new", Site: "field", Role: RoleHub, Relay: true, PublicKey: "b", Address: "10.254.240.6", Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "192.168.31.56:51820", Scope: ScopeSite}}},
		{ID: "robots/plain", Site: "field", Role: RoleHub, PublicKey: "c", Address: "10.254.240.4", Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "192.168.31.54:51820", Scope: ScopeSite}}},
		{ID: "robots/robot-1", Site: "field", Role: RoleLeaf, PublicKey: "d", Address: "10.254.240.7"},
		{ID: "robots/robot-2", Site: "field", Role: RoleLeaf, PublicKey: "e", Address: "10.254.240.8"},
	}
	compute := func(relay string) Result {
		topology.Sites[0].Relay = relay
		result, err := Compute(topology, members)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	carrier := func(config NodeConfig) string {
		for _, peer := range config.Peers {
			if slices.Contains(peer.AllowedIPs, "10.254.240.0/24") {
				return peer.PublicKey
			}
		}
		return ""
	}
	before, after := compute(""), compute("robots/new")
	if before.Relays["robots/robot-1"] != "robots/old" || carrier(before.Configs["robots/robot-1"]) != "a" {
		t.Fatalf("without a named relay, the first of the site: %+v", before.Relays)
	}
	if after.Relays["robots/robot-1"] != "robots/new" || after.Relays["robots/robot-2"] != "robots/new" || carrier(after.Configs["robots/robot-1"]) != "b" {
		t.Fatalf("the named relay: %+v", after.Relays)
	}
	if len(after.Unreachable) != 0 || len(after.Problems) != 0 {
		t.Fatalf("every member reaches every other through the named relay: %v %v", after.Unreachable, after.Problems)
	}
	endpoints := func(config NodeConfig) (list []string) {
		for _, peer := range config.Peers {
			list = append(list, peer.PublicKey+"@"+peer.Endpoint)
		}
		return list
	}
	if !reflect.DeepEqual(endpoints(before.Configs["robots/robot-1"]), endpoints(after.Configs["robots/robot-1"])) {
		t.Fatalf("the leaf dials the same hubs before and after: %v, %v", endpoints(before.Configs["robots/robot-1"]), endpoints(after.Configs["robots/robot-1"]))
	}
	// A hub that does not relay, or a node there is none of, is not replaced by another.
	for _, wrong := range []string{"robots/plain", "robots/gone"} {
		result := compute(wrong)
		if _, has := result.Relays["robots/robot-1"]; has || len(result.Problems["robots/robot-1"]) != 1 || !strings.Contains(result.Problems["robots/robot-1"][0], wrong) {
			t.Fatalf("relay %s: %+v %v", wrong, result.Relays, result.Problems)
		}
	}
}

// A machine that only reaches the Internet, with an address its own site dials: the robot beside it has a tunnel
// straight to it, everything else still goes through the public relay, and no other site changes.
func TestALeafWithASiteEndpointIsDialledByItsOwnSiteAlone(t *testing.T) {
	topology := Topology{Pool: "10.254.240.0/24", MTU: 1380, Interface: "st-wg0", ListenPort: 51820, KeepaliveSeconds: 25,
		Sites: []Site{{Name: "office", Mesh: true}, {Name: "ksyun"}, {Name: "away", Mesh: true}, {Name: "elsewhere"}}}
	members := []Member{
		{ID: "office", Site: "office", Role: RoleHub, PublicKey: "office", Address: "10.254.240.1",
			Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "192.168.60.1:51820", Scope: ScopeSite}}},
		{ID: "relay", Site: "ksyun", Role: RoleHub, Relay: true, PublicKey: "relay", Address: "10.254.240.2",
			Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "203.0.113.1:51820", Scope: ScopePublic}}},
		{ID: "desk", Site: "away", Role: RoleLeaf, PublicKey: "desk", Address: "10.254.240.3"},
		{ID: "robot", Site: "away", Role: RoleLeaf, PublicKey: "robot", Address: "10.254.240.4"},
		{ID: "other", Site: "elsewhere", Role: RoleLeaf, PublicKey: "other", Address: "10.254.240.5"},
	}
	relayed, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	members[2].Endpoints = []v1alpha1.SiteNetworkEndpoint{{Address: "192.168.10.20:51820", Scope: ScopeSite}}
	direct, err := Compute(topology, members)
	if err != nil || len(direct.Problems) != 0 || len(direct.Unreachable) != 0 {
		t.Fatalf("problems %v, unreachable %v, %v", direct.Problems, direct.Unreachable, err)
	}
	for _, id := range []string{"office", "relay", "other"} {
		if !reflect.DeepEqual(direct.Configs[id], relayed.Configs[id]) {
			t.Errorf("%s changed: %+v", id, direct.Configs[id])
		}
	}
	toDesk := Peer{PublicKey: "desk", Endpoint: "192.168.10.20:51820", AllowedIPs: []string{"10.254.240.3/32"}, KeepaliveSeconds: 25}
	if robot := direct.Configs["robot"]; robot.ListenPort != 0 || !reflect.DeepEqual(robot.Peers, append(relayed.Configs["robot"].Peers, toDesk)) {
		t.Errorf("the robot keeps its relay and dials the desk: %+v", robot)
	}
	fromRobot := Peer{PublicKey: "robot", AllowedIPs: []string{"10.254.240.4/32"}}
	if desk := direct.Configs["desk"]; desk.ListenPort != 51820 || !reflect.DeepEqual(desk.Peers, append(relayed.Configs["desk"].Peers, fromRobot)) {
		t.Errorf("the desk keeps its relay and listens for the robot: %+v", desk)
	}
}

func TestLeavesLocalOnlyRelaysThroughSiteHub(t *testing.T) {
	topology := Topology{
		Pool: "10.254.240.0/24", MTU: 1380, Interface: "st-wg0", ListenPort: 51820, KeepaliveSeconds: 25,
		Sites: []Site{
			{Name: "lab", Mesh: true, LeavesLocalOnly: true, LeafUplink: &v1alpha1.SiteNetworkUplink{Gateway: "192.168.0.11"}},
			{Name: "cloud", Mesh: true},
		},
	}
	members := []Member{
		{ID: "lab/hub", Site: "lab", Role: RoleHub, Relay: true, PublicKey: "hub", Address: "10.254.240.1", Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "192.0.2.10:51820", Scope: ScopeSite}}},
		{ID: "lab/robot", Site: "lab", Role: RoleLeaf, PublicKey: "robot", Address: "10.254.240.53"},
		{ID: "cloud/gpu", Site: "cloud", Role: RoleHub, PublicKey: "gpu", Address: "10.254.240.2", NodeAddress: "10.0.2.57", Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "203.0.113.20:51820", Scope: ScopePublic}}},
	}
	result, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Unreachable) != 0 || len(result.Problems) != 0 {
		t.Fatalf("expected full reachability, got unreachable=%v problems=%v", result.Unreachable, result.Problems)
	}
	robot := result.Configs["lab/robot"]
	if len(robot.Peers) != 1 || robot.Peers[0].PublicKey != "hub" {
		t.Fatalf("robot should only dial local hub, got peers=%+v", robot.Peers)
	}
	if !slices.Contains(robot.Peers[0].AllowedIPs, "10.254.240.0/24") || !slices.Contains(robot.Peers[0].AllowedIPs, "10.0.2.57/32") {
		t.Fatalf("robot should route pool and cloud nodeAddress via hub, got allowedIPs=%v", robot.Peers[0].AllowedIPs)
	}
	if len(robot.UplinkRoutes) != 1 || robot.UplinkRoutes[0].Destination != "192.0.2.10/32" {
		t.Fatalf("robot should only have uplink route to local hub, got %+v", robot.UplinkRoutes)
	}
	gpu := result.Configs["cloud/gpu"]
	if len(gpu.Peers) != 1 || gpu.Peers[0].PublicKey != "hub" || !slices.Contains(gpu.Peers[0].AllowedIPs, "10.254.240.53/32") {
		t.Fatalf("cloud hub should reach robot via lab hub, got peers=%+v", gpu.Peers)
	}
	hub := result.Configs["lab/hub"]
	hasGPU := false
	for _, p := range hub.Peers {
		if p.PublicKey == "gpu" && p.Endpoint == "203.0.113.20:51820" {
			hasGPU = true
		}
	}
	if !hasGPU {
		t.Fatalf("lab hub should still dial cloud public endpoint, got peers=%+v", hub.Peers)
	}
}

// The fields of NodeConfig at each level. A field that is added goes in a new
// line here, with DocumentLevel raised in the same commit.
func TestDocumentLevelNamesTheDocument(t *testing.T) {
	levels := []string{
		1: "address dns interface listenPort mtu names names.address names.name peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
		2: "address discovery discovery.hostKeys discovery.intervalSeconds discovery.ports discovery.ranges discovery.relayFrom discovery.relayPort dns interface listenPort mtu names names.address names.name peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
		3: "address discovery discovery.hostKeys discovery.includeUnclassified discovery.intervalSeconds discovery.ports discovery.ranges discovery.relayFrom discovery.relayPort discovery.relayToken discovery.sshPorts dns interface listenPort mtu names names.address names.name peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
		4: "address discovery discovery.hostKeys discovery.includeUnclassified discovery.intervalSeconds discovery.ports discovery.ranges discovery.relayFrom discovery.relayPort discovery.relayToken discovery.sshPorts dns forwards forwards.destination forwards.sources interface listenPort mtu names names.address names.name peers peers.allowedIPs peers.endpoint peers.keepaliveSeconds peers.publicKey routes uplinkRoutes uplinkRoutes.destination uplinkRoutes.gateway",
	}
	var fields []string
	var walk func(prefix string, of reflect.Type)
	walk = func(prefix string, of reflect.Type) {
		for i := range of.NumField() {
			name, _, _ := strings.Cut(of.Field(i).Tag.Get("json"), ",")
			if name == "-" {
				continue
			}
			fields = append(fields, prefix+name)
			if element := of.Field(i).Type; (element.Kind() == reflect.Slice || element.Kind() == reflect.Pointer) && element.Elem().Kind() == reflect.Struct {
				walk(prefix+name+".", element.Elem())
			}
		}
	}
	walk("", reflect.TypeOf(NodeConfig{}))
	sort.Strings(fields)
	if tunneldoc.DocumentLevel >= len(levels) || strings.Join(fields, " ") != levels[tunneldoc.DocumentLevel] {
		t.Fatalf("DocumentLevel %d does not name the document: %s", tunneldoc.DocumentLevel, strings.Join(fields, " "))
	}
}

func TestOnlyTheHubsOfASiteThatDeclaresDiscoveryLook(t *testing.T) {
	looked := &Discovery{Ranges: []string{"192.168.31.0/24"}, IntervalSeconds: 30, Ports: []int{22}, HostKeys: []string{"SHA256:factory"}, RelayPort: DiscoveryRelayPort}
	key := func(n byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{n}, 32)) }
	topology := Topology{Pool: "10.254.240.0/24", MTU: 1380, Interface: "st-wg0", ListenPort: 51820, KeepaliveSeconds: 25,
		Sites:     []Site{{Name: "office"}, {Name: "lab", Reaches: []string{"office"}}},
		Discovery: map[string]SiteDiscovery{"lab": {Discovery: *looked, From: "office/hub"}}}
	members := []Member{
		{ID: "office/hub", Site: "office", Role: RoleHub, PublicKey: key(1), Address: "10.254.240.1", Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "10.11.14.128:51820", Scope: ScopeSite}}},
		{ID: "robots/cp", Site: "lab", Role: RoleHub, Relay: true, PublicKey: key(2), Address: "10.254.240.5", Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "10.11.13.192:51820", Scope: ScopeSite}}},
		{ID: "robots/s1u-01-x86", Site: "lab", Role: RoleLeaf, PublicKey: key(3), Address: "10.254.240.3"},
	}
	result, err := Compute(topology, members)
	if err != nil || len(result.Problems) != 0 {
		t.Fatalf("compute: %v %v", err, result.Problems)
	}
	want := *looked
	want.RelayFrom = "10.254.240.1"
	if !reflect.DeepEqual(result.Configs["robots/cp"].Discovery, &want) || result.Configs["robots/s1u-01-x86"].Discovery != nil || result.Configs["office/hub"].Discovery != nil {
		t.Fatalf("discovery of the lab's hub %+v, its leaf %+v, the office's hub %+v", result.Configs["robots/cp"].Discovery, result.Configs["robots/s1u-01-x86"].Discovery, result.Configs["office/hub"].Discovery)
	}
	// A site whose discovery is from a node the network does not have: its hub is told nothing, and says why.
	topology.Discovery["lab"] = SiteDiscovery{Discovery: *looked, From: "office/gone"}
	result, err = Compute(topology, members)
	if err != nil || result.Configs["robots/cp"].Discovery != nil || len(result.Problems["robots/cp"]) != 1 || !strings.Contains(result.Problems["robots/cp"][0], "office/gone") {
		t.Fatalf("discovery from a node that is no member: %v %+v %v", err, result.Configs["robots/cp"].Discovery, result.Problems)
	}
	// The document's hash (configHash) is taken over its keys in sorted order, as they have always been.
	every, _ := json.Marshal(Discovery{HostKeys: []string{"k"}, IncludeUnclassified: true, IntervalSeconds: 30, Ports: []int{22}, Ranges: []string{"r"}, RelayFrom: "f", RelayPort: 1, RelayToken: "t", SSHPorts: []int{2}})
	if string(every) != `{"hostKeys":["k"],"includeUnclassified":true,"intervalSeconds":30,"ports":[22],"ranges":["r"],"relayFrom":"f","relayPort":1,"relayToken":"t","sshPorts":[2]}` {
		t.Fatalf("discovery document %s", every)
	}
}

// The office's hub forwards to its NAS for every member of the cloud site,
// the members of the robots' site and its own included in none; a prefix a
// node holds itself (its Pod network) is advertised and not forwarded.
func TestAHubForwardsToWhatItAdvertisesForTheReceivingSites(t *testing.T) {
	topology, members := liveTopology()
	members[0].Advertise = []v1alpha1.SiteNetworkAdvertisement{
		{CIDR: "10.11.5.12/32", Sites: []string{"ksyun"}, Forward: true},
		{CIDR: "10.11.4.7/32", Forward: true},
		{CIDR: "10.11.4.7/32", Sites: []string{"lab"}, Forward: true},
	}
	members = append(members, Member{ID: "rlark-ksyun-gpu/10-0-2-9", Site: "ksyun", Role: RoleHub, PublicKey: "cloud-9", Address: "10.254.240.9",
		NodeAddress: "10.0.2.9", Endpoints: []v1alpha1.SiteNetworkEndpoint{{Address: "36.103.180.169:51829", Scope: ScopePublic}}})
	result, err := Compute(topology, members)
	if err != nil {
		t.Fatal(err)
	}
	want := []Forward{
		{Destination: "10.11.5.12/32", Sources: []string{"10.254.240.2", "10.254.240.4", "10.254.240.9"}},
		{Destination: "10.11.4.7/32", Sources: []string{"10.254.240.2", "10.254.240.3", "10.254.240.4", "10.254.240.9"}},
	}
	if got := result.Configs["rlark-local-dev-gpu/cailiang"].Forwards; !reflect.DeepEqual(got, want) {
		t.Errorf("the office hub forwards %+v", got)
	}
	for id, config := range result.Configs {
		if id != "rlark-local-dev-gpu/cailiang" && config.Forwards != nil {
			t.Errorf("%s forwards %+v", id, config.Forwards)
		}
	}
	// A new cloud node is let through as soon as it is a member.
	if !slices.Contains(result.Configs["rlark-ksyun-gpu/10-0-2-9"].Routes, "10.11.5.12/32") {
		t.Errorf("the new cloud node has no route to the NAS: %v", result.Configs["rlark-ksyun-gpu/10-0-2-9"].Routes)
	}
}

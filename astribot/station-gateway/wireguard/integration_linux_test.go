//go:build linux

package wireguard

import (
	"net"
	"os"
	"testing"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/routes"
	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// Run only in a disposable network namespace with CAP_NET_ADMIN.
func TestKernelReconciliation(t *testing.T) {
	if os.Getenv("STATION_NETNS_TEST") != "1" {
		t.Skip("requires disposable privileged network namespace")
	}
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	d, err := config.Parse([]byte(`{"interface":"wg-st-test","address":"10.253.0.1/32","listenPort":51820,"mtu":1420,"routes":["10.253.0.2/32"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = (&Interface{Key: key}).Apply(d); err != nil {
		t.Fatal(err)
	}
	if err = (&Interface{Key: key}).Apply(d); err != nil {
		t.Fatalf("restart reconcile: %v", err)
	}
	changed, err := config.Parse([]byte(`{"interface":"wg-st-test","address":"10.253.0.9/32","listenPort":51821,"mtu":1420}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = (&Interface{Key: key}).Apply(changed); err == nil {
		t.Fatal("accepted address migration on existing interface")
	}
	linkBefore, err := netlink.LinkByName("wg-st-test")
	if err != nil {
		t.Fatal(err)
	}
	addresses, err := netlink.AddrList(linkBefore, netlink.FAMILY_V4)
	if err != nil || len(addresses) != 1 || addresses[0].IPNet.String() != "10.253.0.1/32" {
		t.Fatalf("address changed after rejected migration: %v %v", addresses, err)
	}
	if err = (&Interface{Key: key}).Apply(d); err != nil {
		t.Fatalf("recover original configuration: %v", err)
	}
	uplink := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "station-uplink"}}
	if err = netlink.LinkAdd(uplink); err != nil {
		t.Fatal(err)
	}
	addr, _ := netlink.ParseAddr("192.0.2.10/24")
	if err = netlink.AddrAdd(uplink, addr); err != nil {
		t.Fatal(err)
	}
	if err = netlink.LinkSetUp(uplink); err != nil {
		t.Fatal(err)
	}
	_, uplinkDst, _ := net.ParseCIDR("198.51.100.1/32")
	d.Uplinks = []config.Uplink{{Destination: uplinkDst, Gateway: net.ParseIP("192.0.2.1")}}
	if err = (&Interface{Key: key}).Apply(d); err != nil {
		t.Fatalf("add uplink: %v", err)
	}
	if err = (&Interface{Key: key}).Apply(d); err != nil {
		t.Fatalf("reconcile uplink: %v", err)
	}
	d.Uplinks[0].Gateway = net.ParseIP("203.0.113.1")
	if err = (&Interface{Key: key}).Apply(d); err == nil {
		t.Fatal("accepted a gateway in no network of the node")
	}
	d.Uplinks[0].Gateway = net.ParseIP("192.0.2.1")
	conflict := netlink.Route{LinkIndex: uplink.Attrs().Index, Dst: uplinkDst, Gw: net.ParseIP("192.0.2.1"), Src: net.ParseIP("192.0.2.10"), Protocol: 99, Priority: routes.Priority, Table: 254}
	if err = netlink.RouteReplace(&conflict); err != nil {
		t.Fatal(err)
	}
	if err = (&Interface{Key: key}).Apply(d); err == nil {
		t.Fatal("accepted foreign uplink route")
	}
	d.Uplinks = nil
	link, err := netlink.LinkByName("wg-st-test")
	if err != nil {
		t.Fatal(err)
	}
	_, dst, _ := net.ParseCIDR("10.253.0.3/32")
	other := netlink.Route{LinkIndex: link.Attrs().Index, Dst: dst, Protocol: routes.Protocol, Priority: routes.Priority, Table: 254, Type: 1}
	if err = netlink.RouteAdd(&other); err != nil {
		t.Fatal(err)
	}
	_, foreignDst, _ := net.ParseCIDR("10.253.0.4/32")
	foreignRoute := netlink.Route{LinkIndex: link.Attrs().Index, Dst: foreignDst, Protocol: 99, Priority: routes.Priority, Table: 254, Type: 1}
	if err = netlink.RouteAdd(&foreignRoute); err != nil {
		t.Fatal(err)
	}
	if err = (&Interface{Key: key}).Apply(d); err != nil {
		t.Fatal(err)
	}
	for destination, left := range map[*net.IPNet]int{dst: 0, foreignDst: 1} {
		routes, err := netlink.RouteListFiltered(netlink.FAMILY_V4, &netlink.Route{Dst: destination}, netlink.RT_FILTER_DST)
		if err != nil || len(routes) != left {
			t.Fatalf("only this program's own route goes: %s: %v %v", destination, routes, err)
		}
	}
	foreign := &netlink.GenericLink{LinkAttrs: netlink.LinkAttrs{Name: "wg-foreign"}, LinkType: "wireguard"}
	if err = netlink.LinkAdd(foreign); err != nil {
		t.Fatal(err)
	}
	d.Interface = "wg-foreign"
	if err = (&Interface{Key: key}).Apply(d); err == nil {
		t.Fatal("adopted unowned interface")
	}
}

// An enrolled node gains and loses peers without touching the others, and
// removes the routes of a node that left.
func TestKernelIncrementalPeersAndPrunedRoutes(t *testing.T) {
	if os.Getenv("STATION_NETNS_TEST") != "1" {
		t.Skip("requires disposable privileged network namespace")
	}
	key, _ := wgtypes.GeneratePrivateKey()
	first, _ := wgtypes.GeneratePrivateKey()
	second, _ := wgtypes.GeneratePrivateKey()
	peer := func(k wgtypes.Key, address string) string {
		return `{"publicKey":"` + k.PublicKey().String() + `","allowedIPs":["` + address + `/32"],"endpoint":"192.0.2.9:51820","keepaliveSeconds":25}`
	}
	document := func(peers, routes string) *config.Desired {
		d, err := config.Parse([]byte(`{"interface":"wg-st-incr","address":"10.253.1.1/32","listenPort":51830,"mtu":1380,"peers":[` + peers + `],"routes":[` + routes + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	client, err := wgctrl.New()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	one := document(peer(first, "10.253.1.2"), `"10.253.1.2/32"`)
	if err := (&Interface{Key: key}).Apply(one); err != nil {
		t.Fatal(err)
	}
	both := document(peer(first, "10.253.1.2")+","+peer(second, "10.253.1.3"), `"10.253.1.2/32","10.253.1.3/32"`)
	device, _ := client.Device("wg-st-incr")
	if config, changed := deviceConfig(both, key, device); !changed || len(config.Peers) != 1 || config.Peers[0].PublicKey != second.PublicKey() || config.PrivateKey != nil || config.ReplacePeers {
		t.Fatalf("joining node must be the only change: %+v", config)
	}
	if err := (&Interface{Key: key}).Apply(both); err != nil {
		t.Fatal(err)
	}
	if device, _ = client.Device("wg-st-incr"); len(device.Peers) != 2 {
		t.Fatalf("peers after join: %d", len(device.Peers))
	}
	if _, changed := deviceConfig(both, key, device); changed {
		t.Fatal("reconciling the same document must not touch the device")
	}
	if err := (&Interface{Key: key}).Apply(one); err != nil {
		t.Fatal(err)
	}
	device, _ = client.Device("wg-st-incr")
	link, _ := netlink.LinkByName("wg-st-incr")
	routes, err := netlink.RouteList(link, netlink.FAMILY_V4)
	if err != nil || len(device.Peers) != 1 || device.Peers[0].PublicKey != first.PublicKey() || len(routes) != 1 || routes[0].Dst.String() != "10.253.1.2/32" {
		t.Fatalf("after the node left: peers %d, routes %v, %v", len(device.Peers), routes, err)
	}
}

// A node with no port of its own gets one from the kernel, and another when a
// peer it dials has stayed away.
func TestKernelTakesAnotherPort(t *testing.T) {
	if os.Getenv("STATION_NETNS_TEST") != "1" {
		t.Skip("requires disposable privileged network namespace")
	}
	key, _ := wgtypes.GeneratePrivateKey()
	hub, _ := wgtypes.GeneratePrivateKey()
	d, err := config.Parse([]byte(`{"interface":"wg-st-port","address":"10.253.0.3/32","listenPort":0,"mtu":1420,"peers":[{"publicKey":"` + hub.PublicKey().String() + `","endpoint":"192.0.2.1:51820","allowedIPs":["10.253.0.1/32"],"keepaliveSeconds":25}]}`))
	if err != nil {
		t.Fatal(err)
	}
	c, err := wgctrl.New()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	device := &Interface{Key: key}
	port := func() int {
		if err := device.Apply(d); err != nil {
			t.Fatal(err)
		}
		device, err := c.Device(d.Interface)
		if err != nil {
			t.Fatal(err)
		}
		return device.ListenPort
	}
	first := port()
	if again := port(); first == 0 || again != first {
		t.Fatalf("ports %d then %d: the kernel's port must stay while the wait lasts", first, again)
	}
	device.redial.since = time.Now().Add(-time.Minute)
	if second := port(); second == 0 || second == first {
		t.Fatalf("port %d after %d: a peer that stays away must cost a new port", second, first)
	}
}

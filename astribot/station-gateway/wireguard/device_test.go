package wireguard

import (
	"fmt"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func TestUnchangedPeerKeepsLearnedEndpoint(t *testing.T) {
	key, _ := wgtypes.GeneratePrivateKey()
	peerKey, _ := wgtypes.GeneratePrivateKey()
	_, prefix, _ := net.ParseCIDR("10.254.240.3/32")
	keep := time.Duration(0)
	d := &config.Desired{Peers: []wgtypes.PeerConfig{{PublicKey: peerKey.PublicKey(), AllowedIPs: []net.IPNet{*prefix}, PersistentKeepaliveInterval: &keep}}}
	d.ListenPort = 51820
	endpoint := &net.UDPAddr{IP: net.ParseIP("192.0.2.1"), Port: 1234}
	current := &wgtypes.Device{PrivateKey: key, ListenPort: 51820, Peers: []wgtypes.Peer{{PublicKey: peerKey.PublicKey(), AllowedIPs: []net.IPNet{*prefix}, Endpoint: endpoint}}}
	cfg, changed := deviceConfig(d, key, current)
	if changed || len(cfg.Peers) != 0 {
		t.Fatal("an unchanged peer must not be sent to the kernel, which keeps its learned endpoint")
	}
	d.ListenPort = 51821
	cfg, changed = deviceConfig(d, key, current)
	if !changed || cfg.ListenPort == nil || len(cfg.Peers) != 0 || cfg.PrivateKey != nil || cfg.ReplacePeers {
		t.Fatal("a changed device must not replace its peers")
	}
}

func TestPeerChangesAreIncremental(t *testing.T) {
	key, _ := wgtypes.GeneratePrivateKey()
	keep := 25 * time.Second
	var peers []wgtypes.PeerConfig
	var current []wgtypes.Peer
	for i := 0; i < 4; i++ {
		peerKey, _ := wgtypes.GeneratePrivateKey()
		_, prefix, _ := net.ParseCIDR(fmt.Sprintf("10.254.240.%d/32", i+2))
		peers = append(peers, wgtypes.PeerConfig{PublicKey: peerKey.PublicKey(), AllowedIPs: []net.IPNet{*prefix}, PersistentKeepaliveInterval: &keep})
		current = append(current, wgtypes.Peer{PublicKey: peerKey.PublicKey(), AllowedIPs: []net.IPNet{*prefix}, PersistentKeepaliveInterval: keep})
	}
	// The kernel has peers 0..2; the document drops 0, widens 1 and adds 3.
	_, pool, _ := net.ParseCIDR("10.254.240.0/24")
	peers[1].AllowedIPs = append(peers[1].AllowedIPs, *pool)
	d := &config.Desired{Peers: peers[1:]}
	d.ListenPort = 51820
	cfg, changed := deviceConfig(d, key, &wgtypes.Device{PrivateKey: key, ListenPort: 51820, Peers: current[:3]})
	if !changed || cfg.ReplacePeers || cfg.PrivateKey != nil || cfg.ListenPort != nil || len(cfg.Peers) != 3 {
		t.Fatalf("unexpected device update: %+v", cfg)
	}
	if cfg.Peers[0].PublicKey != peers[1].PublicKey || len(cfg.Peers[0].AllowedIPs) != 2 || cfg.Peers[1].PublicKey != peers[3].PublicKey || !cfg.Peers[2].Remove || cfg.Peers[2].PublicKey != peers[0].PublicKey {
		t.Fatalf("expected one update, one addition and one removal; peer 2 untouched: %+v", cfg.Peers)
	}
}

func TestNodeUIDOwnershipMetadataIsOptionalAndValidated(t *testing.T) {
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	valid := fmt.Sprintf(`{"interface":"wg-site","nodeUID":"node-uid","publicKey":%q,"address":"10.253.0.1/32","listenPort":51820,"mtu":1420,"peers":[{"publicKey":%q,"nodeUID":"peer-uid","allowedIPs":["10.253.0.2/32"]}]}`, key.PublicKey().String(), key.PublicKey().String())
	if _, err := config.Parse([]byte(valid)); err != nil {
		t.Fatalf("valid ownership metadata rejected: %v", err)
	}
	invalid := strings.Replace(valid, key.PublicKey().String(), "not-a-key", 1)
	if _, err := config.Parse([]byte(invalid)); err == nil {
		t.Fatal("invalid interface public key accepted")
	}
	legacy := `{"interface":"wg-site","address":"10.253.0.1/32","listenPort":51820,"mtu":1420}`
	if _, err := config.Parse([]byte(legacy)); err != nil {
		t.Fatalf("legacy config without ownership metadata rejected: %v", err)
	}
	desired, err := config.Parse([]byte(fmt.Sprintf(`{"interface":"wg-site","nodeUID":"node-uid","publicKey":%q,"address":"10.253.0.1/32","listenPort":51820,"mtu":1420}`, key.PublicKey().String())))
	if err != nil {
		t.Fatal(err)
	}
	other, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := (&Interface{Key: other}).Apply(desired); err == nil || !strings.Contains(err.Error(), "does not match the host key") {
		t.Fatalf("mismatched configured public key: %v", err)
	}
}

func TestRedialTakesAnotherPortOnlyWhileADialledPeerStaysAway(t *testing.T) {
	hub, _ := wgtypes.GeneratePrivateKey()
	leaf, _ := wgtypes.GeneratePrivateKey()
	endpoint := &net.UDPAddr{IP: net.ParseIP("192.0.2.1"), Port: 51820}
	d := &config.Desired{Peers: []wgtypes.PeerConfig{{PublicKey: hub.PublicKey(), Endpoint: endpoint}, {PublicKey: leaf.PublicKey()}}}
	now := time.Unix(1_800_000_000, 0)
	device := func(hubHandshake time.Time) *wgtypes.Device {
		return &wgtypes.Device{Peers: []wgtypes.Peer{{PublicKey: hub.PublicKey(), LastHandshakeTime: hubHandshake}, {PublicKey: leaf.PublicKey()}}}
	}
	var r redial
	// A peer that is not dialled never counts, and neither does an answering one.
	if r.due(d, device(now.Add(-time.Minute)), now) || r.due(d, device(now.Add(59*time.Minute)), now.Add(time.Hour)) {
		t.Fatal("an answering peer asked for another port")
	}
	r = redial{}
	var taken []time.Duration
	for at := time.Duration(0); at <= 2*time.Hour; at += 10 * time.Second {
		if r.due(d, device(time.Time{}), now.Add(at)) {
			taken = append(taken, at)
		}
	}
	want := []time.Duration{30 * time.Second, 90 * time.Second, 210 * time.Second, 450 * time.Second, 930 * time.Second, 1890 * time.Second, 2850 * time.Second}
	if len(taken) < len(want) || !reflect.DeepEqual(taken[:len(want)], want) {
		t.Fatalf("ports were taken at %v, want %v first", taken, want)
	}
	// Once the peer answers the count starts again.
	if r.due(d, device(now.Add(2*time.Hour)), now.Add(2*time.Hour)) || r.wait != redialFirst {
		t.Fatalf("an answer did not reset the wait: %v", r.wait)
	}
}

func TestListenPortZeroLeavesThePortToTheKernel(t *testing.T) {
	key, _ := wgtypes.GeneratePrivateKey()
	d, err := config.Parse([]byte(`{"interface":"st-wg0","address":"10.254.240.3/32","listenPort":0,"mtu":1380}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg, changed := deviceConfig(d, key, &wgtypes.Device{PrivateKey: key, ListenPort: 40123}); changed || cfg.ListenPort != nil {
		t.Fatalf("the kernel's port was replaced: %+v", cfg)
	}
}

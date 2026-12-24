// Package report tells of the tunnel: the observation station-agent sends on, --status and --check.
package report

import (
	"bytes"
	"encoding/json"
	"io"
	"sort"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/wireguard"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func observedPeers(device *wgtypes.Device) []nodeapi.WireguardPeer {
	peers := make([]nodeapi.WireguardPeer, 0, len(device.Peers))
	for _, peer := range device.Peers {
		observed := nodeapi.WireguardPeer{PublicKey: peer.PublicKey.String(),
			WireguardTraffic: nodeapi.WireguardTraffic{ReceivedBytes: peer.ReceiveBytes, SentBytes: peer.TransmitBytes}}
		if !peer.LastHandshakeTime.IsZero() {
			handshake := peer.LastHandshakeTime.UTC()
			observed.LatestHandshake = &handshake
		}
		peers = append(peers, observed)
	}
	return peers
}

// PublishObservation writes the observation of the interface. It never
// includes a private or preshared key, an endpoint or allowed addresses.
func PublishObservation(path string, d *config.Desired, now time.Time, program string) error {
	link, err := netlink.LinkByName(d.Interface)
	if err != nil {
		return err
	}
	device, err := wireguard.Read(d.Interface)
	if err != nil {
		return err
	}
	addresses, err := netlink.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return err
	}
	values := make([]string, 0, len(addresses))
	for _, address := range addresses {
		values = append(values, address.IPNet.String())
	}
	sort.Strings(values)
	content, _ := json.Marshal(nodeapi.GatewayObservation{ObservedAt: now.UTC(),
		Gateway: &nodeapi.GatewayProgram{DocumentLevel: tunneldoc.DocumentLevel, Digest: program},
		WireguardObservation: nodeapi.WireguardObservation{
			Interface: d.Interface, PublicKey: device.PublicKey.String(), Addresses: values, Peers: observedPeers(device)}})
	return nodefile.Replace(path, bytes.NewReader(content), 0644)
}

// peerStatus differs from nodeapi.WireguardPeer on purpose: its field names are the
// --status contract that station bootstrap (control-plane-preflight.sh) and the
// provisioning node-join workflow read.
type peerStatus struct {
	PublicKey     string     `json:"publicKey"`
	LastHandshake *time.Time `json:"lastHandshake"`
	ReceiveBytes  int64      `json:"receiveBytes"`
	TransmitBytes int64      `json:"transmitBytes"`
}

// WriteStatus deliberately projects only non-secret operational fields.
func WriteStatus(w io.Writer, device *wgtypes.Device) error {
	peers := make([]peerStatus, 0, len(device.Peers))
	for _, p := range observedPeers(device) {
		peers = append(peers, peerStatus{p.PublicKey, p.LatestHandshake, p.ReceivedBytes, p.SentBytes})
	}
	return json.NewEncoder(w).Encode(struct {
		Interface string       `json:"interface"`
		PublicKey string       `json:"publicKey"`
		Peers     []peerStatus `json:"peers"`
	}{device.Name, device.PublicKey.String(), peers})
}

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	"github.com/vishvananda/netlink"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

func readDevice(name string) (*wgtypes.Device, error) {
	client, err := wgctrl.New()
	if err != nil {
		return nil, fmt.Errorf("open wireguard: %w", err)
	}
	defer client.Close()
	device, err := client.Device(name)
	if err != nil {
		return nil, fmt.Errorf("read wireguard device: %w", err)
	}
	return device, nil
}

// peerObservation is what a hub knows of a node that has dropped off: whether
// a session formed and whether anything still arrives.
type peerObservation struct {
	PublicKey       string     `json:"publicKey"`
	LatestHandshake *time.Time `json:"latestHandshake,omitempty"`
	ReceivedBytes   int64      `json:"receivedBytes,omitempty"`
	SentBytes       int64      `json:"sentBytes,omitempty"`
}

func observedPeers(device *wgtypes.Device) []peerObservation {
	peers := make([]peerObservation, 0, len(device.Peers))
	for _, peer := range device.Peers {
		observed := peerObservation{PublicKey: peer.PublicKey.String(),
			ReceivedBytes: peer.ReceiveBytes, SentBytes: peer.TransmitBytes}
		if !peer.LastHandshakeTime.IsZero() {
			handshake := peer.LastHandshakeTime.UTC()
			observed.LatestHandshake = &handshake
		}
		peers = append(peers, observed)
	}
	return peers
}

// observation is the file station-agent forwards. Gateway is this program:
// the sha256 of its file, which is what the keeper and an image digest tell
// builds apart by, and the document level it was compiled with.
type observation struct {
	ObservedAt time.Time `json:"observedAt"`
	Gateway    struct {
		DocumentLevel int    `json:"documentLevel"`
		Digest        string `json:"digest"`
	} `json:"gateway"`
	Interface string            `json:"interface"`
	PublicKey string            `json:"publicKey"`
	Addresses []string          `json:"addresses"`
	Peers     []peerObservation `json:"peers"`
}

// publishObservation writes the observation of the interface. It never
// includes a private or preshared key, an endpoint or allowed addresses.
func publishObservation(path string, d *desired, now time.Time, program string) error {
	link, err := netlink.LinkByName(d.Interface)
	if err != nil {
		return err
	}
	device, err := readDevice(d.Interface)
	if err != nil {
		return err
	}
	addresses, err := netlink.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return err
	}
	values := make([]string, 0, len(addresses))
	for _, address := range addresses {
		if address.IPNet != nil {
			values = append(values, address.IPNet.String())
		}
	}
	sort.Strings(values)
	observed := observation{ObservedAt: now.UTC(), Interface: d.Interface, PublicKey: device.PublicKey.String(),
		Addresses: values, Peers: observedPeers(device)}
	observed.Gateway.DocumentLevel, observed.Gateway.Digest = tunneldoc.DocumentLevel, program
	content, err := json.Marshal(observed)
	if err != nil {
		return err
	}
	return replaceFile(path, bytes.NewReader(content), 0644)
}

// peerStatus differs from peerObservation on purpose: its field names are the
// --status contract that station bootstrap (control-plane.sh) and the
// provisioning node-join workflow read.
type peerStatus struct {
	PublicKey     string     `json:"publicKey"`
	LastHandshake *time.Time `json:"lastHandshake"`
	ReceiveBytes  int64      `json:"receiveBytes"`
	TransmitBytes int64      `json:"transmitBytes"`
}

// writeStatus deliberately projects only non-secret operational fields.
func writeStatus(w io.Writer, device *wgtypes.Device) error {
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

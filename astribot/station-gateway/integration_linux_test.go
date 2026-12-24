//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/heal"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station-gateway/wireguard"
	"golang.zx2c4.com/wireguard/wgctrl"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// A hub whose forwarded network has no way out still says that its tunnel is up.
func TestKernelPassPublishesThoughAForwardFails(t *testing.T) {
	if os.Getenv("STATION_NETNS_TEST") != "1" {
		t.Skip("requires disposable privileged network namespace")
	}
	key, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	document := filepath.Join(directory, "bootstrap.json")
	if err := os.WriteFile(document, []byte(`{"interface":"wg-forward","address":"10.253.7.1/32","listenPort":51827,"mtu":1420,
		"forwards":[{"destination":"198.18.0.0/24","sources":["10.253.7.2"]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	observation := filepath.Join(directory, "wireguard.json")
	tunnel := tunnel{from: config.Sources{Static: document}, files: nodeFiles{observation: observation}, key: key, links: heal.New(filepath.Join(directory, "link.json"), &stationapi.Client{}, time.Now())}
	tunnel.pass()
	if _, err := os.Stat(observation); err != nil {
		t.Fatalf("the tunnel is up and not observed: %v", err)
	}
}

func TestKernelStatus(t *testing.T) {
	if os.Getenv("STATION_NETNS_TEST") != "1" {
		t.Skip("requires disposable privileged network namespace")
	}
	private, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	peerKey, err := wgtypes.GeneratePrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	d, err := config.Parse([]byte(`{"interface":"wg-status","address":"10.253.5.1/32","listenPort":51822,"mtu":1420,"peers":[{"publicKey":"` + peerKey.PublicKey().String() + `","allowedIPs":["10.253.5.2/32"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := wireguard.Apply(d, private, &wireguard.Redial{}); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(t.TempDir(), "observation.json")
	if err := publishObservation(snapshot, d, time.Now(), strings.Repeat("ab", 32)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var observation struct {
		Interface string   `json:"interface"`
		PublicKey string   `json:"publicKey"`
		Addresses []string `json:"addresses"`
	}
	if err := json.Unmarshal(data, &observation); err != nil {
		t.Fatal(err)
	}
	if observation.Interface != "wg-status" || observation.PublicKey != private.PublicKey().String() || len(observation.Addresses) == 0 || observation.Addresses[0] != "10.253.5.1/32" {
		t.Fatalf("unexpected snapshot: %s", data)
	}
	if !bytes.Contains(data, []byte(`"gateway":{"documentLevel":4,"digest":"`+strings.Repeat("ab", 32)+`"}`)) {
		t.Fatalf("snapshot does not state the program: %s", data)
	}
	if bytes.Contains(data, []byte(private.String())) || !bytes.Contains(data, []byte(`"peers":[{"publicKey":"`+peerKey.PublicKey().String()+`"}]`)) {
		t.Fatalf("snapshot leaks the private key or misses the peer: %s", data)
	}
	client, err := wgctrl.New()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Device("wg-absent"); err == nil {
		t.Fatal("missing device accepted")
	}
	device, err := client.Device("wg-status")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := writeStatus(&out, device); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Interface string       `json:"interface"`
		PublicKey string       `json:"publicKey"`
		Peers     []peerStatus `json:"peers"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Interface != "wg-status" || got.PublicKey != private.PublicKey().String() || len(got.Peers) != 1 || got.Peers[0].PublicKey != peerKey.PublicKey().String() || got.Peers[0].LastHandshake != nil || got.Peers[0].ReceiveBytes != 0 || got.Peers[0].TransmitBytes != 0 {
		t.Fatalf("unexpected kernel status: %+v", got)
	}
}

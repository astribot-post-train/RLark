//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/heal"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station-gateway/wireguard"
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
	device := &wireguard.Interface{Key: key}
	tunnel := tunnel{from: config.Sources{Static: document}, files: nodeFiles{observation: observation}, device: device, links: heal.New(filepath.Join(directory, "link.json"), &stationapi.Client{}, device, time.Now())}
	tunnel.pass()
	if _, err := os.Stat(observation); err != nil {
		t.Fatalf("the tunnel is up and not observed: %v", err)
	}
}

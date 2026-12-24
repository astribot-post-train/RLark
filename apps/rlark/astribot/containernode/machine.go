package containernode

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// machine is what an admitted machine has outside Kubernetes: the paths the
// site's programs expect, the tunnel service and the redeemed admission.
type machine struct {
	cfg Config
	// root is "" on the machine; tests put the machine's paths under a directory.
	root string
}

// restore puts the node's kept state where the site's programs and its
// DaemonSets' hostPaths expect a machine's: the WireGuard key, the tunnel's
// configuration, the gateway program the keeper replaces, and the unit drop-ins.
func (m *machine) restore() error {
	for link, kept := range map[string]string{
		"/var/lib/station/wg": "wg",
		"/etc/rlark/station":  "station",
		"/opt/rlark/bin":      "bin",
		"/etc/systemd/system/rlark-station-gateway.service.d": "unit.d",
	} {
		link, kept = filepath.Join(m.root, link), filepath.Join(m.cfg.StateDirectory, kept)
		if err := os.MkdirAll(kept, 0755); err != nil {
			return err
		}
		if current, _ := os.Readlink(link); current == kept {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
			return err
		}
		_ = os.Remove(link) // an empty directory or a link elsewhere; anything else fails below
		if err := os.Symlink(kept, link); err != nil {
			return err
		}
	}
	return nil
}

// PublicKey is the node's WireGuard public key, created with its private key
// in the state directory the first time: what an administrator declares in
// SiteNetwork.spec.nodes before the node can reach Station API.
func PublicKey(cfg Config) (string, error) {
	output, err := exec.Command(filepath.Join(cfg.StateDirectory, "bin/station-gateway"), "--public-key",
		"--key", filepath.Join(cfg.StateDirectory, "wg/private.key")).Output()
	if err != nil {
		return "", fmt.Errorf("station-gateway --public-key: %w", err)
	}
	return strings.TrimSpace(string(output)), nil
}

// sleep waits d or until ctx ends, and says which.
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

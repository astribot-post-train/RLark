package containernode

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreLinksKeptStateAndIsRepeatable(t *testing.T) {
	m := &machine{cfg: Config{StateDirectory: t.TempDir()}, root: t.TempDir()}
	// What a fresh container may have: an empty directory, a link left elsewhere.
	if err := os.MkdirAll(filepath.Join(m.root, "etc/rlark/station"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(m.root, "opt/rlark"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/elsewhere", filepath.Join(m.root, "opt/rlark/bin")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := m.restore(); err != nil {
			t.Fatal(err)
		}
	}
	for link, kept := range map[string]string{"var/lib/station/wg": "wg", "etc/rlark/station": "station", "opt/rlark/bin": "bin",
		"etc/systemd/system/rlark-station-gateway.service.d": "unit.d"} {
		if target, err := os.Readlink(filepath.Join(m.root, link)); err != nil || target != filepath.Join(m.cfg.StateDirectory, kept) {
			t.Errorf("%s -> %q (%v)", link, target, err)
		}
	}
}

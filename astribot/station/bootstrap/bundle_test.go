package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A bundle has every script the machine runs or sources and none of the build's, its tag, and the registry's CA as
// registry-trust writes it: with one newline at its end.
func TestTheBundleIsLaidOut(t *testing.T) {
	bundle, ca := t.TempDir(), filepath.Join(t.TempDir(), "ca")
	if err := os.WriteFile(ca, []byte("CERTIFICATE\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("sh", "lay-out-bundle.sh", bundle, "install-v1-x", ca).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	scripts, _ := filepath.Glob("*.sh")
	scripts = append(scripts, "mount-unit.sh", "volume-image.sh")
	for _, script := range scripts {
		info, err := os.Stat(filepath.Join(bundle, script))
		if ofBuild := script == "build.sh" || strings.HasPrefix(script, "lay-out-"); ofBuild != (err != nil) || !ofBuild && info.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v %v", script, info, err)
		}
	}
	for file, want := range map[string]string{"tag": "install-v1-x\n", "certs.d/registry.rlark.internal:5443/ca.crt": "CERTIFICATE\n"} {
		if got, _ := os.ReadFile(filepath.Join(bundle, file)); string(got) != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(bundle, "certs.d/registry.rlark.internal:5443/hosts.toml")); err != nil {
		t.Error(err)
	}
}

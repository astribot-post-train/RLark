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
	bundle, programs := t.TempDir(), t.TempDir()
	ca, archive := filepath.Join(programs, "ca"), filepath.Join(programs, "archive.tar")
	for file, content := range map[string]string{ca: "CERTIFICATE\n\n", programs + "/station-gateway": "gateway", programs + "/station-bootstrap": "bootstrap"} {
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(bundle, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("sh", "lay-out-bundle.sh", bundle, "install-v1-x", programs, archive, ca).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	// The archive has station-bootstrap beside the bundle's files; the image has it apart.
	listed, err := exec.Command("tar", "-tf", archive).Output()
	if _, inBundle := os.Stat(filepath.Join(bundle, "station-bootstrap")); err != nil || inBundle == nil ||
		!strings.Contains(string(listed), "./station-bootstrap\n") || !strings.Contains(string(listed), "./bin/station-gateway\n") {
		t.Errorf("%v, station-bootstrap in the bundle: %v\n%s", err, inBundle == nil, listed)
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

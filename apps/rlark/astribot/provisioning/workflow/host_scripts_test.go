package workflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// scriptHost is a machine's file tree under a temporary directory, on which host scripts run with stubs of what they
// would do to a real machine.
type scriptHost struct {
	t    *testing.T
	root string
}

func newScriptHost(t *testing.T) scriptHost {
	h := scriptHost{t: t, root: t.TempDir()}
	h.program("bin/systemctl", "[ \"$1\" != show ] || echo inactive")
	for _, name := range []string{"ip", "pgrep", "pkill"} {
		h.program("bin/"+name, "exit 0")
	}
	for _, dir := range []string{"etc/kubernetes/manifests", "etc/systemd/system", "etc/rlark/station", "var/lib/station/wg"} {
		if err := os.MkdirAll(filepath.Join(h.root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func (h scriptHost) write(path, content string, mode os.FileMode) {
	h.t.Helper()
	path = filepath.Join(h.root, path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		h.t.Fatal(err)
	}
}

func (h scriptHost) program(path, body string) { h.write(path, "#!/bin/sh\n"+body+"\n", 0700) }

func (h scriptHost) exists(path string) bool {
	_, err := os.Stat(filepath.Join(h.root, path))
	return err == nil
}

func (h scriptHost) run(script string) (string, error) {
	replaced := []string{}
	for _, dir := range []string{"/var/lib/", "/etc/", "/opt/rlark/", "/run/station"} {
		replaced = append(replaced, dir, h.root+dir)
	}
	command := exec.Command("sh", "-c", strings.NewReplacer(replaced...).Replace(script))
	command.Env = []string{"PATH=" + filepath.Join(h.root, "bin") + ":" + os.Getenv("PATH")}
	command.Stdin = strings.NewReader("{}")
	out, err := command.CombinedOutput()
	return string(out), err
}

func (h scriptHost) must(script string) string {
	h.t.Helper()
	out, err := h.run(script)
	if err != nil {
		h.t.Fatalf("%v: %s", err, out)
	}
	return out
}

// An installer that stopped half way, before or after it began on Kubernetes, is undone by the clear of its making, and
// the host can be claimed by the next one. A complete control plane without a recorded UID is not touched.
func TestAHalfMadeControlPlaneIsClearedAndTheHostClaimedAgain(t *testing.T) {
	const journal = "var/lib/rlark/control-plane/"
	making, next := hostScriptParams{Owner: "making"}, hostScriptParams{Owner: "next"}
	for name, left := range map[string][]string{
		"before Kubernetes": nil,
		"kubeadm init":      {journal + "init-started", "etc/kubernetes/admin.conf"},
		"complete":          {journal + "init-started", journal + "initialized", "etc/kubernetes/admin.conf"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newScriptHost(t)
			h.program("var/lib/rlark/bootstrap/station-bootstrap", `[ -e ../control-plane/init-started ] || { echo 'nothing to undo'; exit 0; }
rm -rf ../control-plane ../../../../etc/kubernetes/admin.conf`)
			h.must(hostScript("claim-provision-host", making))
			h.must(hostScript("bind-provision-installer", making))
			for _, path := range left {
				h.write(path, "", 0600)
			}
			out, err := h.run(hostScript("clear-provision-host", making))
			if name == "complete" {
				if err == nil || !h.exists("etc/kubernetes/admin.conf") {
					t.Fatalf("a control plane of unknown UID was cleared: %s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			h.must(hostScript("claim-provision-host", next))
		})
	}
}

// The UID of the host's cluster is recorded only once the installer has completed it: a kubeadm init that is started
// over makes another.
func TestOnlyACompleteClusterIsRecorded(t *testing.T) {
	h, making := newScriptHost(t), hostScriptParams{Owner: "making"}
	h.program("var/lib/rlark/bootstrap/bin/kubectl", "echo native-uid")
	h.must(hostScript("claim-provision-host", making))
	h.must(hostScript("bind-provision-installer", making))
	if out, err := h.run(hostScript("record-provision-host-cluster", making)); err == nil {
		t.Fatalf("recorded a cluster half made: %s", out)
	}
	h.write("var/lib/rlark/control-plane/initialized", "", 0600)
	h.must(hostScript("record-provision-host-cluster", making))
	if !h.exists("var/lib/rlark/cluster-provision.uid.cluster") {
		t.Fatal("the cluster's UID is not recorded")
	}
}

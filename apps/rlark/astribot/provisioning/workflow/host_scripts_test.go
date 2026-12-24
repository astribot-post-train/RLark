package workflow

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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
	for _, dir := range []string{"/var/lib/", "/var/log/", "/etc/", "/opt/rlark/", "/run/station"} {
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
	making, next := types.UID("making"), types.UID("next")
	for name, left := range map[string][]string{
		"before Kubernetes": nil,
		"kubeadm init":      {journal + "init-started", "etc/kubernetes/admin.conf"},
		"complete":          {journal + "init-started", journal + "initialized", "etc/kubernetes/admin.conf"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newScriptHost(t)
			h.program("var/lib/rlark/bootstrap/station-bootstrap", `[ -e ../control-plane/init-started ] || { echo 'nothing to undo'; exit 0; }
rm -rf ../control-plane ../../../../etc/kubernetes/admin.conf`)
			h.must(provisionHostScript(making, "claim_host"))
			h.must(provisionHostScript(making, "bind_installer"))
			for _, path := range left {
				h.write(path, "", 0600)
			}
			out, err := h.run(provisionHostScript(making, "clear_host"))
			if name == "complete" {
				if err == nil || !h.exists("etc/kubernetes/admin.conf") {
					t.Fatalf("a control plane of unknown UID was cleared: %s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			h.must(provisionHostScript(next, "claim_host"))
		})
	}
}

// The UID of the host's cluster is recorded only once the installer has completed it: a kubeadm init that is started
// over makes another.
func TestOnlyACompleteClusterIsRecorded(t *testing.T) {
	h, making := newScriptHost(t), types.UID("making")
	h.program("var/lib/rlark/bootstrap/bin/kubectl", "echo native-uid")
	h.must(provisionHostScript(making, "claim_host"))
	h.must(provisionHostScript(making, "bind_installer"))
	if out, err := h.run(provisionHostScript(making, "record_host_cluster")); err == nil {
		t.Fatalf("recorded a cluster half made: %s", out)
	}
	h.write("var/lib/rlark/control-plane/initialized", "", 0600)
	h.must(provisionHostScript(making, "record_host_cluster"))
	if !h.exists("var/lib/rlark/cluster-provision.uid.cluster") {
		t.Fatal("the cluster's UID is not recorded")
	}
}

// The code's line runs as the unit, in a log of its own that names the join and ends with the line's exit status, which
// the unit's state and its receipts read back.
func TestTheCodesLineRunsAsAUnitWithItsOwnLog(t *testing.T) {
	h := newScriptHost(t)
	h.write("var/log/rlark-join.log", "RLARK_SSH_JOIN earlier\n", 0600)
	h.program("bin/systemctl", "exit 3")
	h.program("bin/systemd-run", `[ "$*" = "$1 --collect --quiet /bin/sh -c $6" ] && [ "$1" = --unit=rlark-join ] && exec "$4" "$5" "$6"`)
	j := &rlarkv1alpha1.NodeJoin{ObjectMeta: metav1.ObjectMeta{UID: "join-1"}}
	h.must(joinUnitScript(j, "start_unit", `echo "it's" '$HOME'; echo 'RLARK_JOIN_NODE_UID box uid-1' | cat; exit 7`))
	want := "RLARK_SSH_JOIN join-1\nit's $HOME\nRLARK_JOIN_NODE_UID box uid-1\nrlark-join exit 7\n"
	if log, _ := os.ReadFile(filepath.Join(h.root, sshJoinLog)); string(log) != want {
		t.Fatalf("log %q", log)
	}
	if out := h.must(joinUnitScript(j, "unit_state", "")); out != "last=rlark-join exit 7\n" {
		t.Fatalf("state %q", out)
	}
	if out := h.must(joinUnitScript(j, "unit_receipts", "")); out != "RLARK_SSH_JOIN join-1\nRLARK_JOIN_NODE_UID box uid-1\n" {
		t.Fatalf("receipts %q", out)
	}
	if out := h.must(joinUnitScript(j, "follow_unit", "")); out != want {
		t.Fatalf("followed %q", out)
	}
}

func TestAMachineSaysWhetherItReachesStationAPI(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := newScriptHost(t)
	h.program("opt/rlark/bin/station-gateway", `echo '{"peers":[]}'`)
	script := stationReachScript(listener.Addr().String(), "tunnel_status\nprobe_reach")
	if out := h.must(script); out != "status={\"peers\":[]}\nreached=yes\n" {
		t.Fatalf("listening: %q", out)
	}
	_ = listener.Close()
	if out := h.must(script); out != "status={\"peers\":[]}\nreached=no\n" {
		t.Fatalf("closed: %q", out)
	}
}

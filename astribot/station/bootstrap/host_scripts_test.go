package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// host is a machine for the scripts that work on absolute paths: the bundle's scripts with /etc, /var, /run and /opt
// moved under a directory, and the commands they call as stubs.
type host struct {
	t    *testing.T
	root string
}

func newHost(t *testing.T) host {
	h := host{t, t.TempDir()}
	// A stand-in answers with success and nothing, unless a test says otherwise.
	for _, command := range []string{"systemctl", "kubeadm", "kubelet", "kubectl", "ip", "mount", "umount", "sleep", "mkfs.ext4", "debugfs", "ctr", "findmnt", "numfmt", "modprobe"} {
		h.command(command, "")
	}
	h.write("var/lib/rlark/bootstrap/import.log", "")
	h.write("var/lib/rlark/bootstrap/cni/bridge", "")
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h.write("var/lib/rlark/bootstrap/station-bootstrap", "#!/bin/sh\nexec env AS_STATION_BOOTSTRAP=1 "+program+" \"$@\"\n")
	moved := strings.NewReplacer("/etc/", h.root+"/etc/", "/var/", h.root+"/var/", "/run/", h.root+"/run/", "/opt/", h.root+"/opt/")
	scripts, _ := filepath.Glob("*.sh")
	for _, script := range scripts {
		data, err := os.ReadFile(script)
		if err != nil {
			t.Fatal(err)
		}
		h.write("var/lib/rlark/bootstrap/"+filepath.Base(script), moved.Replace(string(data)))
	}
	return h
}

func (h host) path(name string) string { return filepath.Join(h.root, name) }

func (h host) write(name, content string) {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(h.path(name)), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.path(name), []byte(content), 0o755); err != nil {
		h.t.Fatal(err)
	}
}

// command makes a stand-in for a program, on the PATH and in the bundle; each call is a line of the file calls.
func (h host) command(name, body string) {
	script := "#!/bin/sh\necho \"" + name + " $*\" >> " + h.path("calls") + "\n" + body + "\n"
	h.write("bin/"+name, script)
	h.write("var/lib/rlark/bootstrap/bin/"+name, script)
}

func (h host) exists(name string) bool {
	_, err := os.Stat(h.path(name))
	return err == nil
}

func (h host) calls() string {
	data, _ := os.ReadFile(h.path("calls"))
	return string(data)
}

// run gives a shell script to dash on the machine.
func (h host) run(script string, environment ...string) (string, error) {
	command := exec.Command("dash", "-c", "cd "+h.path("var/lib/rlark/bootstrap")+"\n"+script)
	command.Env = append(append(os.Environ(), "PATH="+h.path("bin")+":"+os.Getenv("PATH")), environment...)
	output, err := command.CombinedOutput()
	return string(output), err
}

// A machine that cannot take a control plane over refuses before it waits for the snapshot, which is there only once
// the old control plane has stopped.
func TestASuccessorRefusesBeforeItWaitsForTheSnapshot(t *testing.T) {
	h := newHost(t)
	h.write("etc/kubernetes/manifests/kube-apiserver.yaml", "")
	h.write("var/lib/rlark/bootstrap/station-bootstrap", "#!/bin/sh\ntouch "+h.path("asked")+"\n")
	output, err := h.run("./control-plane.sh", "CONTROL_PLANE_NAME=cp.test.rlark.internal", "POD_SUBNET=10.1.0.0/16", "SERVICE_SUBNET=10.2.0.0/16", "FROM_CONTROL_PLANE=198.18.99.1")
	if err == nil || !strings.Contains(output, "is the control plane of a cluster already") {
		t.Fatalf("not refused: %v\n%s", err, output)
	}
	if h.exists("asked") {
		t.Fatal("the snapshot was asked for before the machine refused")
	}
}

// A worker with a pod on its cluster's pod network passes the pre-flight for that cluster's control plane before it
// has the snapshot, also when the old control plane has stopped answering.
func TestAWorkerPassesThePreflightForItsOwnClustersControlPlane(t *testing.T) {
	h := newHost(t)
	h.write("etc/kubernetes/kubelet.conf", "")
	h.command("ip", "echo '10.1.5.7 dev cali1234 scope link'")
	h.command("ss", "")
	h.command("df", "echo 99999999")
	h.command("kubectl", "exit 1")
	output, err := h.run(`sed '/^case ${1:-} in$/,$d' control-plane.sh > functions.sh; . ./functions.sh
kubelet_socket() { echo /run/c.sock; }; socket_pid() { echo self; }; preflight_machine; preflight_runtime "$(runtime_socket)"`, "POD_SUBNET=10.1.0.0/16", "SERVICE_SUBNET=10.2.0.0/16", "FROM_CONTROL_PLANE=198.18.99.1")
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
}

// The snapshot of another cluster, left by an earlier takeover, is refused in the pre-flight: before the old control
// plane is stopped, and before this machine leaves its cluster. One of its own cluster is gone on with, also by a
// machine that has left and holds no CA.
func TestASnapshotLeftByAnotherClustersTakeoverIsRefused(t *testing.T) {
	for _, test := range []struct {
		trusted string
		refused bool
	}{{"other", true}, {"own", false}, {"", false}} {
		h := newHost(t)
		h.command("ss", "")
		h.command("df", "echo 99999999")
		h.write("snapshot/pki/ca.crt", "own")
		h.write("var/lib/rlark/control-plane-handover/etcd-20260101-000000.db", "")
		if output, err := h.run("tar -cf " + h.path("var/lib/rlark/control-plane-handover/pki.tar") + " -C " + h.path("snapshot") + " pki/ca.crt"); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		if test.trusted != "" {
			h.write("etc/kubernetes/pki/ca.crt", test.trusted)
		}
		output, err := h.run(`sed '/^case ${1:-} in$/,$d' control-plane.sh > functions.sh; . ./functions.sh; preflight_machine`,
			"POD_SUBNET=10.1.0.0/16", "SERVICE_SUBNET=10.2.0.0/16", "FROM_CONTROL_PLANE=198.18.99.1")
		if refused := err != nil && strings.Contains(output, "holds the snapshot of another cluster"); refused != test.refused || (err != nil) != test.refused {
			t.Errorf("the machine trusts %q: refused %v, want %v: %v\n%s", test.trusted, refused, test.refused, err, output)
		}
	}
}

// A machine leaves the cluster it is a node of without a drain only for that cluster's own control plane: the one that
// hands over to it, or a snapshot with the CA it trusts.
func TestAMachineKnowsItsOwnClustersControlPlane(t *testing.T) {
	h := newHost(t)
	h.write("etc/kubernetes/pki/ca.crt", "own")
	for _, cluster := range []string{"own", "other"} {
		h.write(cluster+"/pki/ca.crt", cluster)
		if output, err := h.run("tar -cf " + h.path(cluster+"/pki.tar") + " -C " + h.path(cluster) + " pki/ca.crt"); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
	}
	for setting, want := range map[string]string{
		"FROM_CONTROL_PLANE=198.18.99.1":       "yes from " + h.path("var/lib/rlark/control-plane-handover"),
		"FROM_SNAPSHOT=" + h.path("own"):       "yes from " + h.path("own"),
		"FROM_SNAPSHOT=" + h.path("other"):     " from " + h.path("other"),
		"CONTROL_PLANE_NAME=cp.rlark.internal": " from ",
	} {
		output, err := h.run(`sed '/^case ${1:-} in$/,$d' control-plane.sh > functions.sh; . ./functions.sh; own=; if takes_over_own_cluster; then own=yes; fi; echo "$own from $(snapshots_from)"`, setting)
		if err != nil || output != want+"\n" {
			t.Errorf("%s: %q %v, want %q", setting, output, err, want)
		}
	}
}

// admittedAgain is a machine with the tunnel of an earlier membership at 198.18.99.7, admitted by a code at 198.18.99.8.
func admittedAgain(t *testing.T) (h host, environment []string) {
	h = newHost(t)
	document := func(address string) string {
		return `{"address":"` + address + `/32","peers":[{"endpoint":"192.0.2.1:51820"}],"names":[{"name":"cp.test.rlark.internal","address":"` + address + `"}]}`
	}
	h.write("etc/rlark/station/bootstrap.json", document("198.18.99.8"))
	h.write("var/lib/station/wg/last-applied.json", document("198.18.99.7"))
	h.write("run/station-network/config.json", document("198.18.99.7"))
	h.command("ip", `[ -e `+h.path("gone")+` ] && address=198.18.99.8 || address=198.18.99.7
case "$*" in "link del st-wg0") touch `+h.path("gone")+` ;; "-4 -o addr show dev st-wg0") echo "4: st-wg0 inet $address/32" ;; esac`)
	h.command("df", "echo 99999999")
	// The old tunnel has no answer from the peers of the new document.
	h.command("station-gateway", "")
	return h, []string{"CONTROL_PLANE_NAME=cp.test.rlark.internal", "POD_SUBNET=10.1.0.0/16", "SERVICE_SUBNET=10.2.0.0/16", "TUNNEL_ADDRESS=198.18.99.8"}
}

// tunnelOfBefore reports whether the earlier membership's tunnel is as it was.
func (h host) tunnelOfBefore() bool {
	return h.exists("var/lib/station/wg/last-applied.json") && h.exists("run/station-network/config.json") &&
		!strings.Contains(h.calls(), "ip link del") && !strings.Contains(h.calls(), "systemctl stop")
}

// A machine admitted by a code goes by the address of that code. The tunnel an earlier membership left on it, over which
// it reaches its old cluster, stays through the pre-flight and goes when the new one is installed.
func TestAControlPlaneAdmittedByACodeLeavesTheTunnelOfBefore(t *testing.T) {
	h, environment := admittedAgain(t)
	const functions = `sed '/^case ${1:-} in$/,$d' control-plane.sh > functions.sh; . ./functions.sh; disk() { :; }; `
	output, err := h.run(functions+`preflight_tunnel; echo "at $ADDRESS on $(tunnel_document)"`, environment...)
	if err != nil || !strings.Contains(output, "at 198.18.99.8 on "+h.path("etc/rlark/station/bootstrap.json")) {
		t.Fatalf("%v\n%s", err, output)
	}
	if !h.tunnelOfBefore() {
		t.Fatalf("the pre-flight changed the tunnel:\n%s", h.calls())
	}
	output, err = h.run(functions+`tunnel_service() { :; }; ADDRESS=198.18.99.8; install_tunnel`, environment...)
	if err != nil || h.exists("var/lib/station/wg/last-applied.json") || h.exists("run/station-network/config.json") || !strings.Contains(h.calls(), "ip link del st-wg0") {
		t.Fatalf("%v\n%s\n%s", err, output, h.calls())
	}
}

// A control plane given another cluster's code by mistake refuses it and keeps its own tunnel.
func TestAControlPlaneRefusesAnotherClustersCodeWithItsTunnelUp(t *testing.T) {
	h, environment := admittedAgain(t)
	h.write("var/lib/rlark/control-plane/init-started", "")
	h.write("var/lib/rlark/control-plane/initialized", "")
	h.write("var/lib/rlark/control-plane/cluster", "name=cp.live.rlark.internal address=198.18.99.7")
	output, err := h.run("./control-plane.sh", append(environment, "SYSTEM_RESERVED_MEMORY=0Mi", "NODE_NAME=w1")...)
	if err == nil || !strings.Contains(output, "is a control plane already") {
		t.Fatalf("not refused as a control plane: %v\n%s", err, output)
	}
	if !h.tunnelOfBefore() {
		t.Fatalf("the refusal changed the tunnel:\n%s", h.calls())
	}
}

// A control plane handed over already gives its snapshot to the successor a later handover names.
func TestAHandoverRunAgainServesTheSuccessorItNames(t *testing.T) {
	h := newHost(t)
	for name, content := range map[string]string{"initialized": "", "handed-over": "2026-01-01 00:00:00", "name": "cp.test.rlark.internal", "snapshot-dir": "/snapshots"} {
		h.write("var/lib/rlark/control-plane/"+name, content)
	}
	h.write("etc/systemd/system/.keep", "")
	h.command("ip", `echo "4: st-wg0 inet 198.18.99.1/32"`)
	output, err := h.run("./control-plane.sh handover", "SUCCESSOR=w2")
	unit, _ := os.ReadFile(h.path("etc/systemd/system/rlark-control-plane-handover.service"))
	if err != nil || !strings.Contains(string(unit), "snapshot-serve 198.18.99.1:6444 w2 /snapshots") || !strings.Contains(h.calls(), "systemctl restart rlark-control-plane-handover") {
		t.Fatalf("%v\n%s\n%s", err, output, unit)
	}
	if strings.Contains(h.calls(), "disable --now kubelet") {
		t.Fatalf("the control plane was stopped twice:\n%s", h.calls())
	}
}

// A handover that failed after the API was stopped is taken back by resume.
func TestResumeTakesUpAHandoverThatStoppedHalfway(t *testing.T) {
	h := newHost(t)
	h.write("var/lib/rlark/control-plane/name", "cp.test.rlark.internal\n")
	h.write("var/lib/rlark/control-plane/held/kube-apiserver.yaml", "")
	h.write("etc/kubernetes/manifests/etcd.yaml", "")
	h.write("run/station-network/config.json", `{"names":[]}`)
	output, err := h.run("./control-plane.sh resume")
	if err != nil || !h.exists("etc/kubernetes/manifests/kube-apiserver.yaml") {
		t.Fatalf("the API server's pod is not back: %v\n%s", err, output)
	}
}

// A machine whose reset failed while it left its cluster is put back into it by undo.
func TestUndoPutsBackAMachineThatStoppedWhileLeaving(t *testing.T) {
	h := newHost(t)
	for name, content := range map[string]string{"leaving": "", "socket": "/run/containerd.sock\n", "old-cluster/etc-kubernetes/kubelet.conf": "old", "old-cluster/kubelet/config.yaml": ""} {
		h.write("var/lib/rlark/control-plane/"+name, content)
	}
	h.write("etc/hosts", "127.0.0.1 localhost\n")
	output, err := h.run("./control-plane.sh undo")
	if err != nil || !h.exists("etc/kubernetes/kubelet.conf") || !strings.Contains(h.calls(), " uncordon ") {
		t.Fatalf("the machine is not back in its cluster: %v\n%s", err, output)
	}
}

// The pods that hold the old control plane's address are started again by the run that finds the API answering, also
// when that is not the run that made the control plane.
func TestTheNetworkIsRestartedByALaterRun(t *testing.T) {
	h := newHost(t)
	h.write("var/lib/rlark/control-plane/from-snapshot", "etcd-1.db\n")
	h.write("var/lib/rlark/control-plane/restart-network", "")
	for range 2 {
		// The functions alone: what follows them runs the installation.
		if output, err := h.run(`sed '/^case ${1:-} in$/,$d' control-plane.sh > functions.sh; . ./functions.sh; api_up`); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
	}
	if restarts := strings.Count(h.calls(), "rollout restart daemonset kube-proxy calico-node"); restarts != 1 {
		t.Fatalf("%d restarts, want one:\n%s", restarts, h.calls())
	}
}

// The runtime endpoint of a node is in its kubelet's flags, which kubeadm before 1.34 wrote alone, or in either of the
// configuration files, quoted or not.
func TestTheRuntimeEndpointOfALeftInstallation(t *testing.T) {
	for file, content := range map[string]string{
		"kubeadm-flags.env":    `KUBELET_KUBEADM_ARGS="--container-runtime-endpoint=unix:///run/containerd-fleet/containerd.sock --node-ip=10.0.0.1"` + "\n",
		"config.yaml":          `containerRuntimeEndpoint: "unix:///run/containerd-fleet/containerd.sock"` + "\n",
		"instance-config.yaml": "containerRuntimeEndpoint: unix:///run/containerd-fleet/containerd.sock\n",
	} {
		h := newHost(t)
		h.write("var/lib/kubelet/"+file, content)
		if output, err := h.run(". ./lib.sh; . ./lib-runtime.sh; runtime_endpoint"); err != nil || output != "/run/containerd-fleet/containerd.sock\n" {
			t.Errorf("%s: %q, %v", file, output, err)
		}
	}
}

// A machine that was a node before names the volumes its kubelet's and its runtime's data are in.
func TestTheVolumesAMachineKept(t *testing.T) {
	h := newHost(t)
	h.write("var/lib/rlark/volumes/kubelet.img", "1234")
	h.command("findmnt", `case "$*" in *kubelet) echo /dev/loop7 ;; *) exit 1 ;; esac`)
	h.command("losetup", `[ "$4" = /dev/loop7 ] && echo `+h.path("var/lib/rlark/volumes/kubelet.img"))
	if output, err := h.run(". ./lib.sh; . ./lib-volumes.sh; volumes_kept"); err != nil || output != "kubelet=4:"+h.path("var/lib/kubelet")+"\n" {
		t.Fatalf("%q, %v", output, err)
	}
}

// A declared volume is made once, mounted by a unit of its own, and refused at another size.
func TestADeclaredVolumeIsMadeAndMounted(t *testing.T) {
	h := newHost(t)
	h.command("numfmt", `case $1 in --from=iec) cat "`+h.path("size")+`" ;; *) cat ;; esac`)
	h.command("fallocate", `[ -z "${NO_ROOM:-}" ] && printf 1234 > "$3"`)
	h.command("systemd-escape", "echo data.mount")
	h.write("etc/systemd/system/.keep", "")
	h.write("size", "4\n")
	volumes := func(settings ...string) (string, error) {
		return h.run("set -eu; . ./lib.sh; . ./mount-unit.sh; . ./volume-image.sh; . ./lib-volumes.sh; volumes", append(settings, "NODE_VOLUMES=data=4:"+h.path("data"))...)
	}
	image := "var/lib/rlark/volumes/data.img"
	if output, err := volumes("NO_ROOM=1"); err == nil || !strings.Contains(output, "FAILED: make the volume data of 4 in ") || h.exists(image) || h.exists(image+".new") {
		t.Fatalf("on a full disk: %v\n%s", err, output)
	}
	for range 2 {
		if output, err := volumes(); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
	}
	unit, _ := os.ReadFile(h.path("etc/systemd/system/data.mount"))
	if !strings.Contains(string(unit), "What="+h.path(image)+"\nWhere="+h.path("data")+"\nType=ext4\nOptions=loop\n") ||
		strings.Count(h.calls(), "mkfs.ext4 ") != 1 || !strings.Contains(h.calls(), "systemctl start data.mount\n") {
		t.Fatalf("%s\n%s", unit, h.calls())
	}
	// In use, it is left alone: its directory keeps its mode, and systemd has nothing to read again.
	h.command("mountpoint", "")
	if err := os.Chmod(h.path("data"), 0o700); err != nil {
		t.Fatal(err)
	}
	reloads := strings.Count(h.calls(), "daemon-reload")
	output, err := volumes()
	if data, _ := os.Stat(h.path("data")); err != nil || data.Mode().Perm() != 0o700 || strings.Count(h.calls(), "daemon-reload") != reloads {
		t.Fatalf("a mounted volume was touched (%v): %v\n%s", data.Mode(), err, output)
	}
	h.write("size", "8\n")
	if output, err := volumes(); err == nil || !strings.Contains(output, "a volume is not resized") {
		t.Fatalf("at another size: %v\n%s", err, output)
	}
}

// A path that is mounted already keeps its root's mode: its service may have closed it to others.
func TestAMountedVolumeKeepsItsMode(t *testing.T) {
	for name, tc := range map[string]struct {
		mountpoint string
		mode       os.FileMode
		started    bool
	}{"mounted": {"", 0o700, false}, "not mounted": {"exit 1", 0o755, true}} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			h.command("systemd-escape", "echo data.mount")
			h.command("mountpoint", tc.mountpoint)
			h.write("etc/systemd/system/.keep", "")
			if err := os.Mkdir(h.path("data"), 0o700); err != nil {
				t.Fatal(err)
			}
			if output, err := h.run("set -eu; . ./mount-unit.sh; mount_unit data /data.img " + h.path("data") + " loop"); err != nil {
				t.Fatalf("%v\n%s", err, output)
			}
			if info, err := os.Stat(h.path("data")); err != nil || info.Mode().Perm() != tc.mode {
				t.Fatalf("the volume's root: %v, %v, want mode %o", info, err, tc.mode)
			}
			if calls := h.calls(); !strings.Contains(calls, "systemctl enable -q data.mount") ||
				strings.Contains(calls, "systemctl start data.mount") != tc.started {
				t.Fatalf("calls:\n%s", calls)
			}
		})
	}
}

// A control plane whose Node cannot be read for a moment is annotated all the same, and the run goes on.
func TestAFailedReadOfTheNodeLeadsToItsAnnotations(t *testing.T) {
	h := newHost(t)
	output, err := h.run(`set -eu; . ./control-plane-cluster.sh; node_field() { return 1; }; node_install() { echo "installed $*"; }; annotations settings spec; echo "changed=$changed"`)
	if err != nil || output != "installed settings ok\nchanged=annotations\n" {
		t.Fatalf("%v\n%s", err, output)
	}
}

// containerd 2 lists two directories by default; the site's registry is trusted in the first, not in one named by both.
func TestTheRegistryIsTrustedInTheFirstDirectoryOfAList(t *testing.T) {
	h := newHost(t)
	h.write("var/lib/rlark/bootstrap/certs.d/registry/ca.crt", "")
	h.write("etc/hosts", "")
	h.command("containerd", `echo "      config_path = '`+h.path("certs.d")+`:`+h.path("docker")+`'"`)
	output, err := h.run(`. ./lib.sh; . ./lib-runtime.sh; ctr_of() { echo ` + h.path("bin/ctr") + `; }; socket_pid() { echo self; }; registry /run/c.sock`)
	if err != nil || !h.exists("certs.d/registry/ca.crt") {
		t.Fatalf("the CA is not in the first directory: %v\n%s", err, output)
	}
}

// A node's name is the one its kubelet has by a flag, else the hostname.
func TestANodeIsNamedAsItsKubeletIs(t *testing.T) {
	h := newHost(t)
	h.command("hostname", "echo Machine")
	for flags, want := range map[string]string{"--node-ip=10.0.0.1 --hostname-override=n1": "n1\n", "--node-ip=10.0.0.1": "machine\n"} {
		h.write("var/lib/kubelet/kubeadm-flags.env", `KUBELET_KUBEADM_ARGS="`+flags+`"`)
		if output, err := h.run(". ./lib.sh; . ./lib-own-node.sh; node_name"); err != nil || output != want {
			t.Errorf("%s: %q, %v", flags, output, err)
		}
	}
	h.write("etc/default/kubelet", `KUBELET_EXTRA_ARGS="--hostname-override=gpu-07"`)
	h.write("var/lib/kubelet/kubeadm-flags.env", `KUBELET_KUBEADM_ARGS="--node-ip=10.0.0.1"`)
	if output, err := h.run(". ./lib.sh; . ./lib-own-node.sh; node_name"); err != nil || output != "gpu-07\n" {
		t.Errorf("from the distribution's file: %q, %v", output, err)
	}
}

// What an upgrade says of a node's installation is said of one the installer made, and of no other.
func TestOnlyAnInstalledNodeIsAnnotated(t *testing.T) {
	h := newHost(t)
	const annotate = `set -eu; . ./lib.sh; . ./lib-own-node.sh; NODE_NAME=n1; annotate_install n1 state=back`
	if output, err := h.run(annotate); err != nil || strings.Contains(h.calls(), "annotate") {
		t.Fatalf("%v\n%s%s", err, output, h.calls())
	}
	h.write("var/lib/rlark/bootstrap/tag", "install-v1-x\n")
	output, err := h.run(annotate + "; node_install settings ok; cat " + h.path("etc/rlark/node-install"))
	if err != nil || !strings.Contains(h.calls(), "annotate node n1 rlark.io/node-install-spec=install-v1-x."+strings.TrimSpace(output)+" rlark.io/node-install-state=ok rlark.io/node-volumes= --overwrite\n") {
		t.Fatalf("%v\n%s%s", err, output, h.calls())
	}
}

// The snapshot a control plane takes: etcd's under its time, the keys beside it, and the newest that are to stay.
func TestTheSnapshotServiceKeepsTheNewest(t *testing.T) {
	h := newHost(t)
	h.command("ctr", `case "$*" in *"images ls"*) echo registry/etcd:3.6 ;; *"snapshot save"*) echo new > `+h.path("var/lib/etcd/rlark-snapshot.db")+` ;; esac`)
	h.write("var/lib/etcd/member", "")
	for _, key := range []string{"ca.crt", "ca.key", "sa.key", "sa.pub", "front-proxy-ca.crt", "front-proxy-ca.key", "etcd/ca.crt", "etcd/ca.key"} {
		h.write("etc/kubernetes/pki/"+key, "")
	}
	h.write("snapshots/etcd-20200101-040000.db", "")
	h.write("snapshots/etcd-20200102-040000.db", "")
	settings := []string{"SOCKET=/run/c.sock", "CTR=" + h.path("bin/ctr"), "ETCD_SNAPSHOT_DIR=" + h.path("snapshots"), "ETCD_SNAPSHOT_KEEP=2"}
	output, err := h.run("touch -d 2020-01-01 "+h.path("snapshots/etcd-20200101-040000.db")+"; touch -d 2020-01-02 "+h.path("snapshots/etcd-20200102-040000.db")+"; ./etcd-snapshot.sh", settings...)
	if err != nil || !strings.HasPrefix(output, "etcd-") {
		t.Fatalf("%v\n%s", err, output)
	}
	if h.exists("snapshots/etcd-20200101-040000.db") || !h.exists("snapshots/etcd-20200102-040000.db") || !h.exists("snapshots/pki.tar") {
		t.Fatalf("the snapshots that stay are not the newest two:\n%s", output)
	}
}

// What an upgrade puts back is the node as it was before that upgrade: a run at the cluster's own version before it, or
// an upgrade that was rolled back, leaves nothing it takes for its own; a run that goes on after a failed one does.
func TestAnUpgradeKeepsTheNodeAsItWasBeforeIt(t *testing.T) {
	h := newHost(t)
	h.write("var/lib/rlark/bootstrap/station-bootstrap", "#!/bin/sh\ncat \"$2\"\n")
	h.write("var/lib/kubelet/kubeadm-flags.env", "")
	h.write("var/backups/rlark-kube-upgrade/v1.36.6/.keep", "")
	kept := "var/backups/rlark-kube-upgrade/v1.36.6/"
	run := func(target, settings string) string {
		t.Helper()
		h.write("etc/kubernetes/kubelet.conf", settings)
		h.write("var/lib/kubelet/config.yaml", settings)
		output, err := h.run(`set -eu; B=$PWD BIN=`+h.path("bin")+` from=v1.36.6 keep=`+h.path(kept)+`; as_node() { :; }
. ./lib-kubelet.sh; . ./upgrade-control.sh; keep_before_upgrade`, "KUBE_VERSION="+target)
		if err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		var found []string
		for _, name := range []string{"etc-kubernetes/kubelet.conf", "kubelet/config.yaml", "kubelet-overrides.yaml"} {
			data, _ := os.ReadFile(h.path(kept + name))
			found = append(found, string(data))
		}
		return strings.Join(found, " ")
	}
	for _, step := range []struct{ target, settings, want string }{
		{"v1.36.6", "a", "a a a"},
		{"v1.36.6", "b", "b b b"},
		{"v1.37.0", "c", "c c c"},
		{"v1.37.0", "half-upgraded", "c c c"},
	} {
		if got := run(step.target, step.settings); got != step.want {
			t.Fatalf("to %s with settings %s: kept %q, want %q", step.target, step.settings, got, step.want)
		}
	}
	h.write("etc/systemd/system/.keep", "")
	h.command("curl", "")
	output, err := h.run(`set -eu; . ./lib.sh; . ./lib-kubelet.sh; BIN=`+h.path("bin")+`; disarm() { :; }
. ./upgrade-rollback.sh; phase_rollback`, "KUBE_VERSION=v1.36.6")
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	if got := run("v1.37.0", "d"); got != "d d d" {
		t.Fatalf("after a rollback: kept %q", got)
	}
}

// An upgrade that failed because the API did not answer keeps the node's own kubelet settings when it is run again.
func TestAnUpgradeRunAgainStillKeepsTheKubeletSettings(t *testing.T) {
	h := newHost(t)
	h.write("var/lib/rlark/bootstrap/station-bootstrap", "#!/bin/sh\ncat \"$2\"\n")
	h.write("var/lib/kubelet/config.yaml", "cpuManagerPolicy: static")
	h.write("var/lib/kubelet/kubeadm-flags.env", "")
	h.write("etc/kubernetes/kubelet.conf", "")
	h.write("keep/.keep", "")
	run := func(api string) (string, error) {
		return h.run(`set -eu; B=$PWD BIN=`+h.path("bin")+` from=v1.36.6 keep=`+h.path("keep")+`; as_node() { `+api+`; }
. ./lib-kubelet.sh; . ./upgrade-control.sh; keep_before_upgrade`, "KUBE_VERSION=v1.37.0")
	}
	if output, err := run("false"); err == nil || h.exists("keep/kubelet-overrides.yaml") {
		t.Fatalf("without the API: %v, or a patch file was left\n%s", err, output)
	}
	output, err := run(":")
	kept, _ := os.ReadFile(h.path("keep/kubelet-overrides.yaml"))
	if err != nil || string(kept) != "cpuManagerPolicy: static" {
		t.Fatalf("run again: %v, kept %q\n%s", err, kept, output)
	}
}

// Run again, the installer restarts the kubelet and takes a snapshot only where it wrote something they read, whatever
// it changed before them.
func TestAnotherRunRestartsOnlyWhatItRewrote(t *testing.T) {
	h := newHost(t)
	h.write("var/lib/rlark/control-plane/initialized", "")
	h.write("etc/systemd/system/.keep", "")
	h.write("opt/rlark/bin/.keep", "")
	run := func(reserved string) string {
		t.Helper()
		h.write("calls", "")
		output, err := h.run(`sed '/^case ${1:-} in$/,$d' control-plane.sh > functions.sh; . ./functions.sh
ctr_of() { echo ctr; }; changed=images; install_kubelet; snapshots /run/c.sock; echo "changed: $changed"`, "SYSTEM_RESERVED_CPU=1", "SYSTEM_RESERVED_MEMORY="+reserved)
		if err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		return output
	}
	const kubelet, snapshot = "systemctl restart kubelet\n", "systemctl start rlark-etcd-snapshot.service\n"
	run("1Gi")
	if calls := h.calls(); !strings.Contains(calls, kubelet) || !strings.Contains(calls, snapshot) {
		t.Fatalf("the first run:\n%s", calls)
	}
	output := run("1Gi")
	if calls := h.calls(); strings.Contains(calls, kubelet) || strings.Contains(calls, snapshot) || !strings.Contains(output, "changed: images\n") {
		t.Fatalf("the same again:\n%s%s", output, calls)
	}
	run("2Gi")
	if calls := h.calls(); !strings.Contains(calls, kubelet) || strings.Contains(calls, snapshot) {
		t.Fatalf("another reservation:\n%s", calls)
	}
}

// What a control plane's machine keeps by default leaves the control plane what it may use.
func TestTheDefaultReservationPassesThePreflight(t *testing.T) {
	for _, workloads := range []string{"no", "yes"} {
		h := newHost(t)
		h.command("nproc", "echo 32")
		output, err := h.run(`sed '/^case ${1:-} in$/,$d' control-plane.sh > functions.sh; . ./functions.sh
awk() { case "$*" in *MemTotal*) echo 131072000 ;; *MemAvailable*) echo 100000000 ;; *) command awk "$@" ;; esac; }
preflight_resources; echo "$SYSTEM_RESERVED_MEMORY"`, "WORKLOADS="+workloads)
		if err != nil {
			t.Errorf("WORKLOADS=%s: %v\n%s", workloads, err, output)
		}
	}
}

// Calico's manifest is set to the cluster: the pods' MTU, and the settings of calico-node before those of its address
// pool, as deep as they are.
func TestCalicoIsSetToTheCluster(t *testing.T) {
	h := newHost(t)
	h.write("calico.yaml", `  veth_mtu: "0"
            # - name: CALICO_IPV4POOL_IPIP
            - name: CALICO_IPV4POOL_IPIP
              value: "Always"
`)
	output, err := h.run(". ./control-plane-cluster.sh; calico_for_this_cluster "+h.path("calico.yaml"), "POD_MTU=1360", "TUNNEL_INTERFACE=st-wg0", "POD_SUBNET=10.1.0.0/16")
	const want = `  veth_mtu: "1360"
            # - name: CALICO_IPV4POOL_IPIP
            - name: IP_AUTODETECTION_METHOD
              value: "interface=st-wg0"
            - name: CALICO_IPV4POOL_CIDR
              value: "10.1.0.0/16"
            - name: FELIX_IGNORELOOSERPF
              value: "true"
            - name: CALICO_IPV4POOL_IPIP
              value: "Always"
`
	if err != nil || output != want {
		t.Fatalf("%v\n%s", err, output)
	}
}

// Swap turned on since the images phase is refused before the kubelet is replaced.
func TestSwapIsRefusedBeforeTheKubeletIsReplaced(t *testing.T) {
	h := newHost(t)
	h.write("node/kubelet", "old")
	output, err := h.run(`set -eu; . ./lib.sh; . ./lib-kubelet.sh; . ./upgrade-kubelet.sh; refuse_swap() { fail "swap is on"; }; phase_kubelet`,
		"KUBE_VERSION=v1.37.0", "from=v1.36.6", "keep="+h.path("keep"), "BIN="+h.path("node"))
	kept, _ := os.ReadFile(h.path("node/kubelet"))
	if err == nil || !strings.Contains(output, "swap is on") || string(kept) != "old" || strings.Contains(h.calls(), "systemctl") {
		t.Fatalf("%v, the kubelet is %q\n%s%s", err, kept, output, h.calls())
	}
}

// An upgraded node's tunnel service runs the bundle's station-gateway from one restart, whether or not its unit changed;
// a document that cannot be read leaves the service as it is.
func TestAnUpgradeRenewsTheTunnelService(t *testing.T) {
	h := newHost(t)
	h.write("etc/systemd/system/.keep", "")
	h.write("etc/rlark/station/resolv.conf", "")
	h.write("opt/rlark/bin/station-gateway", "old")
	h.command("station-gateway", "")
	renew := func(document string) (string, error) {
		h.write("calls", "")
		h.write("etc/rlark/station/bootstrap.json", document)
		return h.run("set -eu; . ./lib.sh; . ./lib-tunnel.sh; . ./upgrade-confirm.sh; renew_tunnel_service")
	}
	if output, err := renew("not a document"); err == nil || strings.Contains(h.calls(), "restart") || h.exists("etc/systemd/system/rlark-station-gateway.service") {
		t.Fatalf("an unreadable document: %v\n%s\n%s", err, output, h.calls())
	}
	for _, unit := range []string{"new", "unchanged"} {
		h.write("opt/rlark/bin/station-gateway", "old")
		output, err := renew(`{"interface":"st-hub0"}`)
		written, _ := os.ReadFile(h.path("etc/systemd/system/rlark-station-gateway.service"))
		if err != nil || strings.Count(h.calls(), "systemctl restart rlark-station-gateway\n") != 1 || !strings.Contains(string(written), "addr show dev st-hub0 ") {
			t.Fatalf("%s unit: %v\n%s\n%s\n%s", unit, err, output, h.calls(), written)
		}
	}
}

// The watchdog of an upgrade puts the node's old kubelet and its configuration back by itself, and says how that went.
func TestTheWatchdogPutsTheOldKubeletBack(t *testing.T) {
	for healthy, want := range map[string]struct {
		says  string
		fails bool
	}{"exit 0": {"back on v1.36.6, whose kubelet is healthy", false}, "exit 1": {"whose kubelet is NOT healthy 2 min after its start either", true}} {
		h := newHost(t)
		h.command("curl", healthy)
		h.command("journalctl", "echo its log")
		h.write("keep/bin/kubelet", "old")
		h.write("keep/kubelet/config.yaml", "old")
		h.write("keep/kubelet/kubeadm-flags.env", "old")
		h.write("var/lib/kubelet/config.yaml", "new")
		h.write("node/kubelet", "new")
		h.write("etc/systemd/system/.keep", "")
		watch := h.path("var/lib/rlark/kube-upgrade")
		if output, err := h.run(`set -eu; . ./lib.sh; . ./upgrade-kubelet.sh; arm_watchdog`,
			"KUBE_VERSION=v1.37.0", "from=v1.36.6", "keep="+h.path("keep"), "BIN="+h.path("node"), "WATCH="+watch); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		output, err := h.run("env -i PATH=$PATH sh " + watch + "/restore.sh")
		if (err != nil) != want.fails {
			t.Fatalf("%s: %v\n%s", healthy, err, output)
		}
		for file, content := range map[string]string{"node/kubelet": "old", "var/lib/kubelet/config.yaml": "old", "keep/kubelet-failed.log": "its log\n"} {
			if got, _ := os.ReadFile(h.path(file)); string(got) != content {
				t.Errorf("%s: %q, want %q", file, got, content)
			}
		}
		if said, _ := os.ReadFile(watch + "/restored"); !strings.Contains(string(said), want.says) {
			t.Errorf("says %q, want %q", said, want.says)
		}
		if h.exists("node/kubectl") || !strings.Contains(h.calls(), "systemctl disable --now rlark-kube-upgrade-watchdog.timer\nsystemctl restart kubelet\n") {
			t.Errorf("the timer goes before the kubelet starts, and no kubectl is given:\n%s", h.calls())
		}
	}
}

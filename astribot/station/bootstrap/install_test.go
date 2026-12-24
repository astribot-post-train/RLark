package main

import (
	"net"
	"os"
	"strings"
	"testing"
)

// install runs install.sh on a machine whose kubeadm join is a stand-in: JOIN_FAILS makes it, and the reset after it,
// fail; RESET_FAILS every reset; NO_RESOLV keeps the tunnel service from writing the name servers.
func install(t *testing.T, h host, environment ...string) (string, error) {
	h.command("kubeadm", `case $1 in
join) cp "$3" `+h.path("joined.yaml")+`; [ -z "${JOIN_FAILS:-}" ] ;;
reset) [ -z "${RESET_FAILS:-}" ] && { [ -z "${JOIN_FAILS:-}" ] || [ ! -e `+h.path("joined.yaml")+` ]; } ;;
esac`)
	h.command("systemctl", `[ "$*" != "restart rlark-station-gateway" ] || [ -n "${NO_RESOLV:-}" ] || : > `+h.path("etc/rlark/station/resolv.conf"))
	h.command("kubelet", "echo Kubernetes v1.36.6")
	h.command("kubectl", `case "$*" in *bootID*) echo "uid-1 $(cat /proc/sys/kernel/random/boot_id) True" ;; esac`)
	h.command("ip", `case "$*" in *"route get"*) echo "10.9.0.1 dev st-wg0 src 198.18.99.8 uid 0" ;; *"addr show"*) echo "4: st-wg0 inet 198.18.99.8/32" ;; esac`)
	for command, body := range map[string]string{"getent": "echo 10.9.0.1 STREAM", "sysctl": "echo 1", "df": `printf 'h\n/dev/x 100 0 90 10%% /\n'`, "station-gateway": "", "containerd": "", "ss": "", "systemd-tmpfiles": ""} {
		h.command(command, body)
	}
	for _, file := range []string{"etc/hosts", "etc/kubernetes/.keep", "etc/sysctl.d/.keep", "etc/modules-load.d/.keep", "etc/systemd/system/.keep", "var/lib/rlark/bootstrap/images/pause.ref",
		"var/lib/rlark/bootstrap/images/node.tar", "var/lib/rlark/bootstrap/tag"} {
		h.write(file, "")
	}
	return h.run("./install.sh", append([]string{"JOIN_API_SERVER=cp.test.rlark.internal:6443", "JOIN_TOKEN=token", "JOIN_CA_HASH=hash", "NODE_NAME=n1", "NODE_LABELS=",
		"NODE_TAINTS=", "TUNNEL_ADDRESS=198.18.99.8", "TUNNEL_INTERFACE=st-wg0"}, environment...)...)
}

// A machine joins with its tunnel address, labels and taints, and says which Node it became.
func TestAMachineJoins(t *testing.T) {
	for taints, want := range map[string]string{
		"":                                   "  taints: []\n",
		"dedicated:NoSchedule":               "  taints:\n  - {key: \"dedicated\", value: \"\", effect: \"NoSchedule\"}\n",
		"gpu=yes:NoSchedule,held=:NoExecute": "  taints:\n  - {key: \"gpu\", value: \"yes\", effect: \"NoSchedule\"}\n  - {key: \"held\", value: \"\", effect: \"NoExecute\"}\n",
	} {
		h := newHost(t)
		output, err := install(t, h, "NODE_LABELS=a=b", "NODE_TAINTS="+taints)
		if err != nil || !strings.Contains(output, "RLARK_JOIN_NODE_UID n1 uid-1\n") {
			t.Fatalf("%v\n%s", err, output)
		}
		joined, _ := os.ReadFile(h.path("joined.yaml"))
		if !strings.HasSuffix(string(joined), want) || !strings.Contains(string(joined), `{name: node-ip, value: "198.18.99.8"}`) || !strings.Contains(string(joined), `"a=b,station.rlark.io/network=host"`) {
			t.Fatalf("joined with\n%s", joined)
		}
	}
}

// A tunnel service that does not write the pods' name servers ends the join there, before the kubelet that reads them,
// and so does the next run, which finds the service enabled and running; once they are written, the machine joins.
func TestAMachineWithoutNameServersDoesNotJoin(t *testing.T) {
	h := newHost(t)
	for run := 1; run <= 2; run++ {
		output, err := install(t, h, "NO_RESOLV=1")
		if err == nil || !strings.Contains(output, "has not written "+h.path("etc/rlark/station/resolv.conf")) || h.exists("joined.yaml") {
			t.Fatalf("run %d: %v\n%s", run, err, output)
		}
	}
	if output, err := install(t, h); err != nil || !h.exists("joined.yaml") {
		t.Fatalf("%v\n%s", err, output)
	}
}

// A machine its vendor holds gets the tunnel and no kubelet.
func TestAMachineItsVendorHoldsDoesNotJoin(t *testing.T) {
	h := newHost(t)
	h.write("etc/tmpfiles.d/.keep", "")
	output, err := install(t, h, "RLARK_HOLDER=vendor")
	if err != nil || h.exists("joined.yaml") || !h.exists("etc/tmpfiles.d/rlark-held.conf") || !strings.Contains(h.calls(), "systemctl disable --now kubelet containerd-fleet") || !strings.Contains(h.calls(), "systemd-tmpfiles --create") {
		t.Fatalf("%v\n%s", err, output)
	}
}

// A machine that leaves another cluster for its new one goes back to it when the reset fails half-way, the kubelet
// stopped by then, and when the join fails; the join that fails is said, also when the reset after it fails.
func TestAMachineWhoseMoveFailsGoesBackToItsCluster(t *testing.T) {
	for failure, said := range map[string]string{"RESET_FAILS=1": "FAILED: kubeadm reset; its log is", "JOIN_FAILS=1": "FAILED: kubeadm join\n"} {
		t.Run(failure, func(t *testing.T) {
			h := newHost(t)
			listener, err := net.Listen("unix", h.path("c.sock"))
			if err != nil {
				t.Skipf("no unix socket at this path: %v", err)
			}
			defer listener.Close()
			for name, content := range map[string]string{"config.yaml": "containerRuntimeEndpoint: unix://" + h.path("c.sock") + "\n", "kubeadm-flags.env": "", "pki/key": ""} {
				h.write("var/lib/kubelet/"+name, content)
			}
			h.write("etc/kubernetes/kubelet.conf", "old")
			output, err := install(t, h, "RLARK_MIGRATE=node", failure)
			if err == nil || !strings.Contains(output, said) || !strings.Contains(output, "the old kubelet is started with its old identity") {
				t.Fatalf("%v\n%s", err, output)
			}
			if kept, _ := os.ReadFile(h.path("etc/kubernetes/kubelet.conf")); string(kept) != "old" || !strings.Contains(h.calls(), "systemctl start kubelet") {
				t.Fatalf("the machine is not back in its cluster:\n%s", output)
			}
		})
	}
}

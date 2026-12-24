package addons

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func videoRelayPod(t *testing.T, values map[string]string) corev1.PodSpec {
	t.Helper()
	all := map[string]string{"image": "registry/rlark/agent@sha256:1", "nodeSelector": "kubernetes.io/hostname=relay-node",
		"fleetOrigin": "http://10.254.240.1:33334", "rlarkOrigin": "http://10.254.240.1:18081"}
	maps.Copy(all, values)
	return render(t, "video-relay", all)[0].(*appsv1.Deployment).Spec.Template.Spec
}

var officeRelay = map[string]string{"listen": "0.0.0.0:8890", "reader": "10.254.240.2", "viewerRate": ""}

// video-relay beside the robots reads them itself and serves the relay below; the one in the cloud reads that one and
// caps its viewers. Neither has any privilege while nothing is shaped.
func TestVideoRelayRendersBothSides(t *testing.T) {
	cloud := map[string]string{"listen": "10.254.240.2:8890", "upstream": "ws://10.254.240.1:8890"}
	for host, side := range map[string]struct {
		values map[string]string
		args   []string
	}{
		"0.0.0.0":      {officeRelay, []string{"--listen=0.0.0.0:8890", "--upstream=", "--reader=10.254.240.2", "--viewer-rate="}},
		"10.254.240.2": {cloud, []string{"--listen=10.254.240.2:8890", "--upstream=ws://10.254.240.1:8890", "--reader=", "--viewer-rate=20mbit"}},
	} {
		pod := videoRelayPod(t, side.values)
		relay := pod.Containers[0]
		args := append(side.args, "--fleet-origin=http://10.254.240.1:33334", "--rlark-origin=http://10.254.240.1:18081")
		probe := relay.ReadinessProbe.TCPSocket
		if !pod.HostNetwork || pod.HostPID || len(pod.Containers) != 1 || pod.NodeSelector["kubernetes.io/hostname"] != "relay-node" ||
			!slices.Equal(relay.Args, args) || probe.Host != host || probe.Port.IntValue() != 8890 || *relay.SecurityContext.AllowPrivilegeEscalation {
			t.Fatalf("the relay on %s: %+v", host, pod)
		}
	}
}

func shapingRelay(t *testing.T) corev1.PodSpec {
	values := maps.Clone(officeRelay)
	maps.Copy(values, map[string]string{"uplinkInterface": "st-wg0", "uplinkNetworks": "10.254.240.2/32,172.27.0.0/23",
		"uplinkRate": "90mbit", "shapingImage": "registry/rlark/busybox@sha256:2"})
	return videoRelayPod(t, values)
}

func TestVideoRelayRendersTheShaping(t *testing.T) {
	item, _ := Catalog.Get("video-relay")
	missing := MissingRequired(item.Meta(), map[string]string{"image": "i", "listen": "l", "fleetOrigin": "f", "rlarkOrigin": "r", "uplinkInterface": "st-wg0"})
	if !slices.Equal(missing, []string{"reader", "uplinkNetworks", "uplinkRate", "shapingImage"}) {
		t.Fatalf("shaping without its values: missing %v", missing)
	}
	pod := shapingRelay(t)
	shape := pod.Containers[1]
	env := map[string]string{}
	for _, variable := range shape.Env {
		env[variable.Name] = variable.Value
	}
	if !pod.HostPID || !*shape.SecurityContext.Privileged || shape.Image != "registry/rlark/busybox@sha256:2" ||
		!maps.Equal(env, map[string]string{"INTERFACE": "st-wg0", "NETWORKS": "10.254.240.2/32,172.27.0.0/23", "UPLINK_RATE": "90mbit",
			"VIDEO_RATE": "16mbit", "READER": "10.254.240.2", "PORT": "8890"}) {
		t.Fatalf("the shaping %+v", shape)
	}
}

// The shaping script on an interface of its own network namespace: which class each packet takes, put back when it is
// taken off, and gone after TERM.
func TestVideoRelayShapes(t *testing.T) {
	if err := exec.Command("unshare", "-Urn", "tc", "qdisc", "show").Run(); err != nil {
		t.Skipf("no network namespace of one's own here: %v", err)
	}
	shape := shapingRelay(t).Containers[1]
	dir := t.TempDir()
	// The node is this namespace, and 10 s are half a second.
	os.WriteFile(dir+"/nsenter", []byte("#!/bin/sh\nshift 5\nexec \"$@\"\n"), 0o755)
	script := strings.ReplaceAll(strings.ReplaceAll(shape.Args[0], "/tmp/shaped", dir+"/shaped"), "sleep 10", "sleep 0.5")
	os.WriteFile(dir+"/shape.sh", []byte(script), 0o755)
	os.WriteFile(dir+"/trial.sh", []byte(`set -e
cd "$1"
ip link add st-wg0 type dummy
ip addr add 10.254.240.1/24 dev st-wg0
ip link set st-wg0 up
ip route add 172.27.0.0/23 dev st-wg0
# The dummy answers no ARP: a fixed neighbour lets the packets out.
for a in 10.254.240.2 10.254.240.41 172.27.0.9; do ip neigh add $a lladdr 02:00:00:00:00:01 dev st-wg0; done
sh shape.sh > log 2>&1 & shaping=$!
until [ -f shaped ]; do sleep 0.1; done
sent() { tc -s class show dev st-wg0 | awk -v c="$1" '$1 == "class" { on = ($3 == c) } on && $1 == "Sent" { print $4 }'; }
send() { timeout 0.3 python3 -c "
import socket
s = socket.socket()
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(('10.254.240.1', $2))
s.connect(('$1', 5000))" || true; }
step() { before="$(sent 1:10) $(sent 1:20)"; send $2 $3; echo "$1: $before -> $(sent 1:10) $(sent 1:20)"; }
step video 10.254.240.2 8890
step upload 10.254.240.2 8891
step upload-behind-the-hub 172.27.0.9 8890
step robot 10.254.240.41 8890
tc class show dev st-wg0
tc qdisc del dev st-wg0 root
sleep 1.5
tc class show dev st-wg0 | grep -c htb
kill $shaping
wait $shaping
echo "after: $(tc class show dev st-wg0 | wc -l)"
cat log
`), 0o755)
	command := exec.Command("unshare", "-Urn", "bash", dir+"/trial.sh", dir)
	command.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	for _, variable := range shape.Env {
		command.Env = append(command.Env, fmt.Sprintf("%s=%s", variable.Name, variable.Value))
	}
	command.WaitDelay = 30 * time.Second
	raw, err := command.CombinedOutput()
	out := string(raw)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Count(out, "putting it back") != 1 {
		t.Errorf("put back other than once:\n%s", out)
	}
	for _, want := range []string{
		"video: 0 0 -> 0 1\n", "upload: 0 1 -> 1 1\n", "upload-behind-the-hub: 1 1 -> 2 1\n", "robot: 2 1 -> 2 1\n",
		"1:1 root rate 90Mbit ceil 90Mbit", "1:10 parent 1:1 leaf 10: prio 0 rate 1Mbit ceil 90Mbit", "1:20 parent 1:1 leaf 20: prio 7 rate 1Mbit ceil 16Mbit",
		"\n3\nafter: 0\n", "shaping removed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// hack runs a script of ../hack with a stand-in for kubectl (its arguments after --kubeconfig FILE are $*, the calls
// are logged) and without its pauses.
func hack(t *testing.T, kubectl string, script string, arguments ...string) (output, calls string, err error) {
	bin := t.TempDir()
	for name, body := range map[string]string{
		"kubectl": "shift 2; echo \"$*\" >> \"$D/calls\"\n" + kubectl,
		"sleep":   "",
		"curl":    `printf '{"admission":{"node_name":"n1","cluster_id":"new","expires_at":"later"},"command":"curl https://api/b/abcdefgh | sh"}\n201'`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/bash\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"ca", "token"} {
		if err := os.WriteFile(filepath.Join(bin, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("bash", append([]string{"../hack/" + script}, arguments...)...)
	command.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "D="+bin, "CA="+bin+"/ca", "RLARK_URL=http://gateway", "RLARK_TOKEN_FILE="+bin+"/token")
	out, err := command.CombinedOutput()
	log, _ := os.ReadFile(filepath.Join(bin, "calls"))
	return string(out), string(log), err
}

// The old control plane is stopped only for a successor that passed its pre-flight and a name the site network can
// give it, and the name moves only when the API has stopped, not when one call fails.
func TestTheControlPlaneMovesOnlyWhenBothSidesAreReady(t *testing.T) {
	const cluster = `
case "$*" in
"get node cp1"*spec.taints*) echo "$TAINT" ;;
"get nodes -l"*) echo cp1 ;;
"get nodes -o name") printf 'node/cp1\nnode/w1\n' ;;
"get node cp1"*) echo 198.18.99.1 ;;
"get node w1"*) echo 198.18.99.2 ;;
*"configmap kubeadm-config"*) printf 'controlPlaneEndpoint: cp.test:6443\n  podSubnet: 10.1.0.0/16\n  serviceSubnet: 10.2.0.0/16\n' ;;
*"get sitenetwork"*) printf 'other\n%s\n' "$NAME" ;;
*"apply -f"*) cat >> "$D/calls" ;;
*"logs job/control-plane-to-w1"*) echo "$SUCCESSOR" ;;
*"get job control-plane-to-w1"*) echo "$REFUSED" ;;
*"get job control-plane-from-cp1"*) echo "$HANDOVER_FAILED" ;;
"get --raw /readyz") n=$(cat "$D/asked" 2>/dev/null || echo 0); echo $((n + 1)) > "$D/asked"; case " $DOWN " in *" $n "*) exit 1 ;; esac ;;
esac`
	const stopped = "1 2 3 4 5 6 7 8 9 10 11 12 13 14 15"
	for name, test := range map[string]struct {
		settings, says string
		handedOver     bool
		moved          bool
		workloads      string
	}{
		"both ready":            {"NAME=cp.test SUCCESSOR='pre-flight passed: w1' DOWN='" + stopped + "'", "the nodes are Ready under w1", true, true, "yes"},
		"it runs no other work": {"NAME=cp.test TAINT=NoSchedule SUCCESSOR='pre-flight passed: w1' DOWN='" + stopped + "'", "the nodes are Ready under w1", true, true, "no"},
		"the name is missing":   {"NAME=cp.else", "does not declare cp.test", false, false, ""},
		"the successor":         {"NAME=cp.test SUCCESSOR='FAILED: disk' REFUSED=1", "has not passed its pre-flight", false, false, "yes"},
		"the handover refuses":  {"NAME=cp.test SUCCESSOR='pre-flight passed: w1' HANDOVER_FAILED=1 DOWN='0 1'", "cp1 did not hand over", true, false, "yes"},
	} {
		t.Run(name, func(t *testing.T) {
			output, calls, err := hack(t, test.settings+"\n"+cluster, "move-control-plane.sh", "kubeconfig", "w1", "image")
			if (err == nil) != test.moved || !strings.Contains(output, test.says) {
				t.Fatalf("%v, want %q:\n%s", err, test.says, output)
			}
			// The one that takes over runs the cluster's work exactly if the old one did.
			if test.workloads != "" && !strings.Contains(calls, `{name: WORKLOADS, value: "`+test.workloads+`"}`) {
				t.Errorf("want WORKLOADS=%s:\n%s", test.workloads, calls)
			}
			if handedOver := strings.Contains(calls, "delete job control-plane-from-cp1"); handedOver != test.handedOver {
				t.Errorf("handed over: %v", handedOver)
			}
			if moved := strings.Contains(calls, `"/spec/names/1/address", "value": "198.18.99.2"`); moved != test.moved {
				t.Errorf("the name moved: %v\n%s", moved, calls)
			}
		})
	}
}

// A node whose move failed and that is Ready where it was is not kept out of its cluster by the admission it redeemed.
func TestAMoveThatFailedWithdrawsItsAdmission(t *testing.T) {
	output, calls, err := hack(t, `
case "$*" in
*"get networkenrollments"*" -A "*) echo '{"items":[{"metadata":{"name":"n1","namespace":"old-ns"},"status":{"phase":"Enrolled","tunnelAddress":"198.18.99.3"}}]}' ;;
*"get networkenrollments"*) echo old ;;
*"get sitenetwork"*) echo '{"spec":{"nodes":[]}}' ;;
*"get clusters.rlinf.io new"*) echo new-ns ;;
*"get job"*) echo 1 ;;
*lastHeartbeatTime*) exit 1 ;;
*"get node n1"*) echo True ;;
*"apply -f"*) cat >/dev/null ;;
esac`, "migrate-node.sh", "old", "new", "new", "n1", "api:18443", "image")
	if err == nil || !strings.Contains(output, "n1 did not move") {
		t.Fatalf("%v\n%s", err, output)
	}
	if !strings.Contains(calls, "-n new-ns delete nodeadmissions.station.rlark.io n1") {
		t.Fatalf("the admission stays:\n%s", calls)
	}
}

// A patch upgrade that is told no nodes puts the images on every one of them before the control plane's upgrade, and
// asks the etcd of every control-plane node first.
func TestAPatchUpgradePreparesEveryNode(t *testing.T) {
	output, calls, err := hack(t, `
case "$*" in
"version -o json") echo '{"serverVersion":{"gitVersion":"v1.36.5"}}' ;;
"get nodes -l node-role"*) printf 'node/cp1\nnode/cp2\n' ;;
"get nodes -l !"*) printf 'node/w1\nnode/w2\n' ;;
"get nodes -o jsonpath"*) printf '%s True\n' cp1 cp2 w1 w2 ;;
"-n rlark-system get daemonset"*) exit 1 ;;
"get node "*) echo True ;;
*"get job kube-upgrade-control-"*) echo /1 ;;
*"get job"*) echo 1/ ;;
*"apply -f"*) cat >/dev/null ;;
esac`, "upgrade-cluster.sh", "kubeconfig", "v1.36.6", "image")
	if err == nil || !strings.Contains(output, "phase control failed on cp1") {
		t.Fatalf("%v\n%s", err, output)
	}
	checks, _, _ := strings.Cut(calls, "kube-upgrade-")
	for _, node := range []string{"cp1", "cp2"} {
		if !strings.Contains(checks, "exec etcd-"+node+" -- etcdctl") {
			t.Errorf("the etcd of %s was not asked before the first job:\n%s", node, calls)
		}
	}
	for _, job := range []string{"images-cp1", "images-cp2", "images-w1", "images-w2"} {
		if !strings.Contains(calls, "logs job/kube-upgrade-"+job+"\n") {
			t.Errorf("no job %s:\n%s", job, output)
		}
	}
}

// A listing of the workers that fails ends the run: going on would upgrade the control plane alone and call it done.
func TestAnUpgradeWithoutTheListOfWorkersStartsNothing(t *testing.T) {
	output, calls, err := hack(t, `
case "$*" in
"version -o json") echo '{"serverVersion":{"gitVersion":"v1.36.5"}}' ;;
"get nodes -l node-role"*) echo node/cp1 ;;
"get nodes -l !"*) exit 1 ;;
"-n rlark-system get daemonset"*) exit 1 ;;
"get node "*) echo True ;;
*"get job"*) echo /1 ;;
*"apply -f"*) cat >/dev/null ;;
esac`, "upgrade-cluster.sh", "kubeconfig", "v1.36.6", "image")
	if err == nil || !strings.Contains(calls, "get nodes -l !") || strings.Contains(calls, "kube-upgrade-") {
		t.Fatalf("want a failed run that asked for the workers and started no job: %v\n%s\n%s", err, output, calls)
	}
}

// A node is upgraded, and drained, only once its scheduling state is noted on it: a run that goes on after a failed one
// would otherwise take the drain's cordon for the administrator's.
func TestAnUpgradeStopsWhenTheSchedulingStateIsNotNoted(t *testing.T) {
	output, calls, err := hack(t, `
case "$*" in
"version -o json") echo '{"serverVersion":{"gitVersion":"v1.36.5"}}' ;;
"get nodes -l node-role"*) ;;
"get nodes -l !"*) echo node/w1 ;;
"get nodes -o jsonpath"*) echo w1 True ;;
"-n rlark-system get daemonset"*) exit 1 ;;
*jsonpath*unschedulable*) ;;
"annotate node w1"*) exit 1 ;;
"get node "*) echo True ;;
*"get job"*) echo 1/ ;;
*"apply -f"*) cat >/dev/null ;;
esac`, "upgrade-cluster.sh", "kubeconfig", "v1.36.6", "image")
	if err == nil || !strings.Contains(calls, "annotate node w1 rlark.io/unschedulable-before-upgrade=false") || strings.Contains(calls, "kube-upgrade-control-w1") || strings.Contains(calls, "drain") {
		t.Fatalf("want a run that ends at the note: %v\n%s\n%s", err, output, calls)
	}
}

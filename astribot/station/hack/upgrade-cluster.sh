#!/usr/bin/env bash
# Take a kubeadm cluster one Kubernetes minor version up (or to a newer patch),
# node by node, without logging in to any node. The same command serves every
# robot cluster and any number of nodes.
#
#   upgrade-cluster.sh KUBECONFIG VERSION IMAGE
#
#   IMAGE  the upgrade bundle of VERSION (bootstrap/Dockerfile.installer over the
#          base of VERSION): kubeadm, kubelet, kubectl and every image the
#          version's control plane and nodes run, so that no node needs the internet.
# Order, as kubeadm prescribes: each control-plane node, then every other node,
# one at a time: certificates (control plane) -> etcd snapshot (control plane)
# -> kubeadm upgrade -> drain -> runtime -> kubelet -> confirm -> back to its
# previous scheduling state. A node whose kubelet is at VERSION already is not
# drained. The kubelet phase leaves a watchdog that puts the old kubelet back
# after WATCHDOG_SECONDS (600) unless this script confirms it. It stops at the
# first failed check; ROLLBACK=yes with the old version takes the workers back
# once the control plane is back (upgrade.sh, PHASE=rollback). What a node
# replaced is kept on it in /var/backups/rlark-kube-upgrade/<old version>/;
# the phases are described in bootstrap/upgrade.sh.
# Environment: PULL_SECRET and JOB_NAMESPACE (lib.sh), NODES, WATCHDOG_SECONDS,
# IMAGES_SKIP, ROLLBACK; MANAGEMENT_KUBECONFIG and MANAGEMENT_NAMESPACE for a
# cluster under an RLark agent (the management plane and the cluster's namespace in it).
set -euo pipefail
K=$1 VERSION=$2 IMAGE=$3
. "$(dirname "$0")/lib.sh"
k() { kubectl --kubeconfig "$K" "$@"; }
minor() { echo "$1" | sed -E 's/^v1\.([0-9]+)\..*/\1/'; }
server_version() { k version -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)["serverVersion"]["gitVersion"])'; }
# node_state NODE: its kubelet's version and whether it is Ready.
node_state() { k get node "$1" -o jsonpath='{.status.nodeInfo.kubeletVersion} {.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null; }
# upgraded NODE: Ready at VERSION.
upgraded() { [[ $(node_state "$1") == "$VERSION True" ]]; }
started=$(date +%s)
watchdog=${WATCHDOG_SECONDS:-600}

current=$(server_version)
step=$(( $(minor "$VERSION") - $(minor "$current") ))
[[ $step == 0 || $step == 1 ]] || fail "the cluster is at $current: kubeadm goes one minor version at a time, not to $VERSION"
# Under an RLark agent a node's scheduling follows its management Node: without the management plane the run would
# leave every drained node cordoned there, and the agent cordons it again.
if [[ -z ${ROLLBACK:-} && -z ${MANAGEMENT_KUBECONFIG:-} ]] && k -n rlark-system get daemonset rlark-agent-node >/dev/null 2>&1; then
  fail "this cluster runs under an RLark agent: give MANAGEMENT_KUBECONFIG and MANAGEMENT_NAMESPACE (the cluster's namespace there)"
fi
nodes="$(k get nodes -l node-role.kubernetes.io/control-plane -o name) $(k get nodes -l '!node-role.kubernetes.io/control-plane' -o name)"
# NODES limits the run to these nodes ("node/a node/b", control plane first):
# to go on after a stop, or to leave out a node that cannot be upgraded yet. A
# kubelet may stay up to three minor versions behind the control plane.
nodes=${NODES:-$nodes}
if [[ -z ${ROLLBACK:-} ]]; then
  for item in $nodes; do
    [[ $(k get "$item" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}') == True ]] || fail "${item#node/} is not Ready: a node must be Ready before its upgrade"
  done
fi
stamp "cluster at $current -> $VERSION; order:$(echo $nodes | sed 's#node/# #g')"

# A node that restarts must get its Pod network back without the kubernetes
# Service's address (calico-endpoint.sh says why): set once for the cluster.
[[ -n ${ROLLBACK:-} ]] || "$(dirname "$0")/calico-endpoint.sh" "$K"

# job runs one phase of upgrade.sh on one node and waits for it; the API may
# be away for a while when the phase restarts the control plane.
job() { # node phase
  local node=$1 phase=$2 name status
  name=$(job_name "kube-upgrade-$phase-$node")
  # With its pods: one left of a failed run would be taken for this run's.
  k -n "$NS" delete job "$name" --ignore-not-found --cascade=foreground >/dev/null
  node_job k "$name" "$node" rlark-kube-upgrade upgrade <<ENV
- {name: PHASE, value: $phase}
- {name: KUBE_VERSION, value: $VERSION}
- {name: WATCHDOG_SECONDS, value: "$watchdog"}
- {name: NODE_NAME, value: "$node"}
ENV
  local began=$(date +%s)
  until status=$(k -n "$NS" get job "$name" -o jsonpath='{.status.succeeded}/{.status.failed}' 2>/dev/null) && [[ $status == 1/* || $status == */1 ]]; do
    # No phase takes this long. A kubelet phase that does not end has left a
    # node without a kubelet, the old one included: its Job never reports.
    if (( $(date +%s) - began > watchdog + 300 )); then
      fail "phase $phase on $node has not ended after $(( watchdog + 300 )) s: the node needs a person; on it, /var/lib/rlark/kube-upgrade/restored says what its watchdog did"
    fi
    # A node that cannot pull the bundle would be waited for for ever.
    if k -n "$NS" get pods -l "job-name=$name" -o jsonpath='{.items[*].status.containerStatuses[*].state.waiting.reason}' 2>/dev/null | grep -q -E 'ErrImagePull|ImagePullBackOff'; then
      fail "$node cannot pull $IMAGE (phase $phase); nothing was changed on it by this phase"
    fi
    sleep 2
  done
  k -n "$NS" logs "job/$name" 2>/dev/null | sed 's/^/    /'
  [[ $status == 1/* ]] || fail "phase $phase failed on $node"
}

# Back to VERSION, the version before the last upgrade. The control plane
# first, on its node, where the API cannot be used for it (upgrade.sh,
# PHASE=rollback); then this, for every other node.
if [[ -n ${ROLLBACK:-} ]]; then
  # The snapshot the control plane came back from holds the note the failed
  # run left on its node; the scheduling state itself is the snapshot's.
  k annotate node --all rlark.io/unschedulable-before-upgrade- >/dev/null
  for item in $(k get nodes -l '!node-role.kubernetes.io/control-plane' -o name); do
    node=${item#node/}
    job "$node" rollback
    wait_seconds 300 upgraded "$node" || fail "$node is not back at $VERSION and Ready after 5 min"
    stamp "$node: back at $VERSION and Ready"
  done
  k get nodes -o wide
  exit 0
fi

# kubeadm reaches etcd at the address etcd advertises and verifies etcd's
# certificate for it. On a control-plane node whose address has changed since
# the cluster was made it fails there, with etcd already replaced: each
# control-plane node first issues the certificates that lack an address of
# the node (upgrade.sh, PHASE=certs; nothing is done where none does), and
# nothing else starts unless etcd then answers where it advertises.
for item in $(k get nodes -l node-role.kubernetes.io/control-plane -o name); do
  [[ " $nodes " == *" $item "* ]] || continue
  job "${item#node/}" certs
  wait_seconds 300 api_ready k || fail "the API is not ready 5 min after certs phase on ${item#node/}"
  url=$(k -n kube-system get pod "etcd-${item#node/}" -o jsonpath='{.metadata.annotations.kubeadm\.kubernetes\.io/etcd\.advertise-client-urls}')
  node_etcdctl k "${item#node/}" --endpoints "$url" endpoint health >/dev/null 2>&1 ||
    fail "etcd on ${item#node/} does not answer at $url, the address it advertises, with a certificate valid for it: kubeadm would fail after replacing etcd"
done

# The control plane's upgrade replaces kube-proxy on every node and may move
# CoreDNS to any: each node that runs pods gets the images first.
# A run that only brings NODES up to a control plane already at VERSION rolls
# nothing out to the others.
for node in $(k get nodes -o jsonpath='{range .items[*]}{.metadata.name} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}' | sed -n 's/ True$//p'); do
  [[ $step == 1 || " $nodes " == *" node/$node "* ]] || continue
  # IMAGES_SKIP: nodes left out here (one whose link takes too long for a bundle per hop); they get the images of
  # their own run, and pull kube-proxy's meanwhile.
  [[ " ${IMAGES_SKIP:-} " != *" $node "* ]] || { stamp "$node: images left to its own run (IMAGES_SKIP)"; continue; }
  job "$node" images
done
stamp "images of $VERSION on every Ready node"

# switch_runtime NODE: the runtime every node's kubelet uses, the bundle's containerd-fleet
# (upgrade.sh, PHASE=runtime). A switch from another runtime is made by a unit on
# the node after the phase's Job ended, and is over when the node is Ready on it;
# a switch that fails puts the old runtime back by itself.
switch_runtime() {
  local node=$1 runtime
  job "$node" runtime
  runtime=$(k -n "$NS" logs "job/$(job_name "kube-upgrade-runtime-$node")" 2>/dev/null | sed -n 's/.*the kubelet will run on \(containerd:\/\/[^:]*\):.*/\1/p')
  [[ -n $runtime ]] || return 0
  on_runtime() { [[ $(k get node "$node" -o jsonpath='{.status.nodeInfo.containerRuntimeVersion} {.status.conditions[?(@.type=="Ready")].status}') == "$runtime True" ]]; }
  wait_seconds 300 on_runtime || fail "$node is not Ready on $runtime 5 min after its switch began: /var/lib/rlark/kube-upgrade/runtime-switch.log on it says why (a kubelet not healthy there is back on its old runtime)"
  stamp "$node: Ready on $runtime"
}

# renew_device_plugins NODE: a container that ran through the kubelet's replacement
# may have lost its devices: a GPU device plugin then offers none, or cannot see
# them. The node's device-plugin pods are made anew, and what the node offers checked.
renew_device_plugins() {
  local node=$1 plugins short old now less
  plugins='
import json, sys
for p in json.load(sys.stdin)["items"]:
    if any(o["kind"] == "DaemonSet" for o in p["metadata"].get("ownerReferences", [])) and any(v.get("hostPath", {}).get("path", "").rstrip("/") == "/var/lib/kubelet/device-plugins" for v in p["spec"].get("volumes", [])):
        ready = any(c["type"] == "Ready" and c["status"] == "True" for c in p["status"].get("conditions", []))
        print(p["metadata"]["namespace"] + "/" + p["metadata"]["name"], ready)'
  short='
import json, sys
s = json.load(sys.stdin)["status"]
print(" ".join("%s %s/%s" % (r, s["allocatable"].get(r), c) for r, c in s["capacity"].items() if "/" in r and s["allocatable"].get(r) != c))'
  old=$(k get pods -A --field-selector "spec.nodeName=$node" -o json | python3 -c "$plugins" | cut -d' ' -f1)
  for pod in $old; do k -n "${pod%/*}" delete pod "${pod#*/}" >/dev/null; done
  plugins_back() {
    now=$(k get pods -A --field-selector "spec.nodeName=$node" -o json | python3 -c "$plugins") && [[ $(echo "$now" | grep -c ' True$') == $(echo "$old" | grep -c .) ]] &&
      less=$(k get node "$node" -o json | python3 -c "$short") && [[ -z $less ]]
  }
  wait_seconds 180 plugins_back || fail "$node: 180 s after its device plugins were made anew they are not all Ready or the node offers fewer devices than it has: ${less:-}"
}

for item in $nodes; do
  node=${item#node/}
  # A node whose kubelet runs VERSION already keeps it: its pods are not moved
  # off it (a run at the cluster's own version, which brings a bundle's node
  # settings, drains nothing). The kubelet phase does nothing there, and a
  # restart of the kubelet for its settings stops no container.
  [[ $(k get node "$node" -o jsonpath='{.status.nodeInfo.kubeletVersion}') != "$VERSION" ]] && drain=yes || drain=
  # The scheduling state to return to is kept on the node: a run that goes on
  # after a failed one finds the node cordoned by that one's drain.
  cordoned=$(k get node "$node" -o jsonpath='{.metadata.annotations.rlark\.io/unschedulable-before-upgrade}')
  if [[ -z $cordoned && -n $drain ]]; then
    cordoned=$(k get node "$node" -o jsonpath='{.spec.unschedulable}'); cordoned=${cordoned:-false}
    k annotate node "$node" "rlark.io/unschedulable-before-upgrade=$cordoned" >/dev/null
  fi
  if k get nodes -l node-role.kubernetes.io/control-plane -o name | grep -qx "node/$node"; then
    node_etcdctl k "$node" --endpoints https://127.0.0.1:2379 snapshot save "/var/lib/etcd/rlark-snapshot-before-$VERSION.db" >/dev/null
    stamp "$node: etcd snapshot saved"
  fi
  t0=$(date +%s)
  job "$node" control
  wait_seconds 300 api_ready k || fail "the API is not ready 5 min after control phase on $node"
  stamp "$node: kubeadm phase done in $(( $(date +%s) - t0 )) s"
  [[ -z $drain ]] || k drain "$node" --ignore-daemonsets --delete-emptydir-data --force --pod-selector='app!=rlark-kube-upgrade' --timeout=180s >/dev/null
  [[ -z $drain ]] || switch_runtime "$node"
  t0=$(date +%s)
  job "$node" kubelet
  wait_seconds $(( t0 + watchdog - $(date +%s) )) upgraded "$node" || fail "$node was not Ready at $VERSION within $watchdog s: its watchdog has put the old kubelet back"
  job "$node" confirm
  renew_device_plugins "$node"
  # A node that was not drained, by this run or a failed one, keeps its state.
  if [[ -n $cordoned && $cordoned != true ]]; then
    # Under an RLark agent a node's scheduling state is its management Node's:
    # the agent takes a cordon up to it and puts an uncordon made here back.
    # Both are set: the agent itself may be a pod the drain took off this
    # node, which cannot return to carry the management Node's state down.
    [[ -z ${MANAGEMENT_KUBECONFIG:-} ]] ||
      kubectl --kubeconfig "$MANAGEMENT_KUBECONFIG" -n "$MANAGEMENT_NAMESPACE" patch nodes.rlinf.io "$node" --type=merge -p '{"spec":{"unschedulable":false}}' >/dev/null
    k uncordon "$node" >/dev/null
  fi
  k annotate node "$node" rlark.io/unschedulable-before-upgrade- >/dev/null
  stamp "$node: kubelet $VERSION and Ready in $(( $(date +%s) - t0 )) s"
done
k get nodes -o wide
[[ $(server_version) == "$VERSION" ]]
stamp "cluster at $VERSION in $(( $(date +%s) - started )) s"

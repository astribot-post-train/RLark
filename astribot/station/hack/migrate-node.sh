#!/usr/bin/env bash
# Move a node from the cluster it is in to another registered cluster, without
# logging in to it: an admission into the new cluster is written, and a Job in
# the old cluster runs the bootstrap image on the node, which leaves the old
# cluster and joins the new one (install.sh, leave_old_cluster). The node keeps its
# container runtime and images, its WireGuard key, its tunnel address and
# uplink. The same command serves every node of every cluster.
#
#   migrate-node.sh OLD_KUBECONFIG NEW_KUBECONFIG NEW_CLUSTER_ID NODE STATION_API IMAGE [label=value ...]
#
# Environment: KCP (management kubeconfig), CA (Station API's CA file),
# RLARK_URL and RLARK_TOKEN_FILE (the Gateway that gives out the admission's
# code, and an administrator's token: admit-node.sh), TAINTS, MACHINE,
# PULL_SECRET and JOB_NAMESPACE (lib.sh), TIMEOUT (seconds to Ready in the new cluster; 600). A cluster's control-plane
# node does not move: its cluster would end with it.
# A node that does not become Ready in the new cluster goes back to the old
# one by itself (install.sh); this script then withdraws its admission, so
# that its enrollment in the old cluster stands again.
# Afterwards the node's leftovers in the old cluster are removed: its Node
# object and its NetworkEnrollment (its site node record there).
set -euo pipefail
: "${KCP:=/home/server/rl/management/runtime/kcp-admin.kubeconfig}" "${CA:=/tmp/station-api-ca.crt}"
OLD=$1 NEW=$2 CLUSTER=$3 NODE=$4 STATION_API=$5 IMAGE=$6; shift 6
HERE=$(cd "$(dirname "$0")" && pwd)
. "$HERE/lib.sh"
old() { kubectl --kubeconfig "$OLD" "$@"; }
new() { kubectl --kubeconfig "$NEW" "$@"; }
mgmt() { kubectl --kubeconfig "$KCP" "$@"; }
started=$(date +%s)
TIMEOUT=${TIMEOUT:-600}
elapsed() { echo $(( $(date +%s) - started )); }

# enrollment: the namespace and the tunnel address of the node's record in the site network.
enrollment() {
  mgmt get networkenrollments.station.rlark.io -A -o json | python3 -c '
import json, sys
for e in json.load(sys.stdin)["items"]:
    if e["metadata"]["name"] == sys.argv[1] and e["status"].get("phase") == "Enrolled":
        print(e["metadata"]["namespace"], e["status"]["tunnelAddress"])' "$NODE"
}
# declared_uplink: the gateway the site network declares for the node, if any.
declared_uplink() {
  mgmt -n station-system get sitenetwork default -o json | python3 -c '
import json, sys
for n in json.load(sys.stdin)["spec"]["nodes"]:
    if (n["clusterID"], n["nodeName"]) == tuple(sys.argv[1:3]) and n.get("uplink"):
        print(n["uplink"]["gateway"])' "$old_cluster" "$NODE"
}

# start_move CODE: the Job in the old cluster that runs the installer on the node.
start_move() {
  old -n "$NS" delete job "$job" --ignore-not-found >/dev/null
  migrate_job old "$job" "$NODE" "$STATION_API" "$1" "$CA"
}

# Ready in the new cluster, said by its kubelet after the move began: a
# control plane made from a snapshot holds the node's last word from before.
ready_since() {
  local at
  at=$(new get node "$NODE" -o jsonpath="$READY"' {.status.conditions[?(@.type=="Ready")].lastHeartbeatTime}' 2>/dev/null) ||
    return 1
  [[ $at == True\ * ]] && (( $(date -d "${at#True }" +%s) >= started ))
}
# The Job has failed and the node is Ready where it was: it did not leave,
# or it is back. (A node that has left takes its Job's pod along; that pod
# is called failed in the old cluster some minutes later.)
stayed() { job_failed old "$job" && node_ready old "$NODE"; }
over() { ready_since || stayed; }
# joined: the new cluster has the node enrolled from there.
joined() { [[ $(mgmt -n "$new_namespace" get nodeadmissions.station.rlark.io "$NODE" -o jsonpath='{.status.phase}') == Joined ]]; }
# withdraw: the machine is the old cluster's again: a redeemed admission would keep its enrollment there rejected.
withdraw() {
  mgmt -n "$new_namespace" delete nodeadmissions.station.rlark.io "$NODE" --ignore-not-found >/dev/null
  new delete node "$NODE" --ignore-not-found >/dev/null
}

# wait_until_moved: until the node is Ready in the new cluster; the run ends where it is not, its admission withdrawn.
wait_until_moved() {
  if ! wait_seconds $(( TIMEOUT - $(elapsed) )) over; then
    withdraw
    fail "$NODE is not Ready in $CLUSTER after $TIMEOUT s. The node returns to its old control plane by itself when its" \
      "join fails: old get node $NODE"
  fi
  if stayed && ! ready_since; then
    echo "$NODE did not move: the installer on it failed and the node is Ready under its old control plane. The end of its log:" >&2
    job_log_end old "$job"
    withdraw
    exit 1
  fi
}

# What the node has now is what it keeps.
read -r old_namespace address < <(enrollment) || true
[[ -n ${old_namespace:-} ]] ||
  fail "$NODE has no Enrolled NetworkEnrollment in the management plane: it is not a node of the site network under" \
    "that name (kubectl get networkenrollments.station.rlark.io -A)"
old_cluster=$(mgmt -n "$old_namespace" get networkenrollments.station.rlark.io "$NODE" -o jsonpath='{.spec.clusterID}')
uplink=$(declared_uplink)
if old get nodes -l node-role.kubernetes.io/control-plane -o name | grep -qx "node/$NODE"; then
  fail "$NODE is the control plane of $old_cluster: that cluster would end with it. A control plane moves to another" \
    "machine with its cluster (the installer's control-plane mode, FROM_SNAPSHOT)"
fi
[[ $old_cluster != "$CLUSTER" ]] ||
  fail "$NODE is a node of $CLUSTER already. A cluster whose control plane moves to another machine keeps its nodes" \
    "where they are (the installer's control-plane mode, FROM_SNAPSHOT)"
new_namespace=$(mgmt get clusters.rlinf.io "$CLUSTER" -o jsonpath='{.spec.agentNamespace}')
stamp "$NODE: $old_cluster -> $CLUSTER, keeps $address${uplink:+ uplink $uplink}"

command=$(ADDRESS=$address UPLINK=$uplink TAINTS=${TAINTS:-} "$HERE/admit-node.sh" "$CLUSTER" "$NODE" "$@")
code=$(echo "$command" | tail -1 | sed -n 's#.*/b/\([a-z0-9]*\) .*#\1#p')
job=$(job_name "node-migrate-$NODE")
start_move "$code"
stamp "$NODE: the move is running on the node"
wait_until_moved
stamp "$NODE: Ready in $CLUSTER after $(elapsed) s"
wait_seconds 300 joined ||
  fail "$NODE is Ready in $CLUSTER, and its admission is not Joined after 5 min: it has not enrolled from there (its" \
    "station-agent, its NetworkEnrollment there). Its admission keeps it among its peers meanwhile"
stamp "$NODE: enrolled in $CLUSTER under its own identity after $(elapsed) s"

# What it left behind.
old delete node "$NODE" --ignore-not-found >/dev/null
mgmt -n "$old_namespace" delete networkenrollments.station.rlark.io "$NODE" --ignore-not-found >/dev/null
stamp "$NODE: its site node record in $old_cluster is removed"
new get node "$NODE" -o wide

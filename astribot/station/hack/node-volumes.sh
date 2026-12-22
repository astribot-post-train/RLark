#!/usr/bin/env bash
# Moves the data of a node made before its volumes were declared into them
# (bootstrap/volumes.sh), from the cluster's API, without logging in to it:
#
#   node-volumes.sh KUBECONFIG NODE VOLUMES IMAGE [undo|confirm]
#
#   VOLUMES  as a node is admitted with them (NODE_VOLUMES):
#            "kubelet=60G:/var/lib/kubelet,runtime=150G:/var/lib/containerd-fleet"
#   IMAGE    the installer bundle (astribot/station/bootstrap/build.sh)
#
# The node stops while its data is copied, as for a reboot: its kubelet, its
# container runtime and every container of it; a control plane's API is away
# with them. Its pods start again on it. Nothing else of the cluster is
# touched. The data as it was stays beside each path on the node until
# "confirm" removes it; "undo" goes back to it before that (what pods wrote
# into the volumes since is lost). A move that fails on the node goes back by
# itself. Environment: PULL_SECRET, JOB_NAMESPACE (lib.sh), TIMEOUT (1800 s).
set -euo pipefail
K=$1 NODE=$2 VOLUMES=$3 IMAGE=$4 ACTION=${5:-}
. "$(dirname "$0")/lib.sh"
k() { kubectl --kubeconfig "$K" "$@"; }
TIMEOUT=${TIMEOUT:-1800}
# want: what the node's annotation says once the action is done.
want=$VOLUMES detach='- {name: RLARK_DETACH, value: "1"}'
case $ACTION in
'') ;;
undo) want=undone ;;
confirm) detach= ;;
*) fail "the action is undo or confirm" ;;
esac
node_ready k "$NODE" || fail "$NODE is not Ready"

name=$(job_name "node-volumes-${ACTION:-move}-$NODE")
k -n "$NS" delete job "$name" --ignore-not-found --cascade=foreground >/dev/null
[[ $ACTION == confirm ]] || k annotate node "$NODE" rlark.io/node-volumes- >/dev/null
node_job k "$name" "$NODE" rlark-node-volumes volumes volumes $ACTION <<ENV
$detach
- {name: NODE_NAME, value: "$NODE"}
- {name: NODE_VOLUMES, value: "$VOLUMES"}
ENV
t0=$(date +%s)
stamp "$NODE: ${ACTION:-move into $VOLUMES} (Job $NS/$name)"
if [[ $ACTION == confirm ]]; then
  k -n "$NS" wait --for=condition=complete "job/$name" --timeout=300s >/dev/null || { k -n "$NS" logs "job/$name" >&2; exit 1; }
  k -n "$NS" logs "job/$name" | sed 's/^/    /'
  exit 0
fi
# The Job's pod ends with the node's containers; the node says how it went.
settled() {
  state=$(k get node "$NODE" -o jsonpath='{.metadata.annotations.rlark\.io/node-volumes} {.status.conditions[?(@.type=="Ready")].status}') || return 1
  [[ $state == "$want True" || $state == failed* ]]
}
log="on the node: /var/lib/rlark/bootstrap/volumes.log"
wait_seconds $(( t0 + TIMEOUT - $(date +%s) )) settled ||
  fail "$NODE is not back after $TIMEOUT s (rlark.io/node-volumes: ${state% *}); $log"
[[ $state != failed* ]] || fail "$NODE: the move ${state% *}; $log"
stamp "$NODE: Ready, ${want} in $(( $(date +%s) - t0 )) s"

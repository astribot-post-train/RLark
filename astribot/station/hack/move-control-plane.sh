#!/usr/bin/env bash
# Move a cluster's control plane to another machine of the cluster, without
# logging in to either: a Job on the node that takes over passes its pre-flight
# and waits for the old control plane's last snapshot, a Job on the old one hands it over
# (bootstrap/control-plane.sh: handover with SUCCESSOR, FROM_CONTROL_PLANE),
# and the site network is told that the control plane's name is the new
# machine's. The nodes stay where they are; so does everything in the cluster.
#
#   move-control-plane.sh KUBECONFIG TO_NODE IMAGE
#
#   TO_NODE  a worker of the cluster, at the installer's Kubernetes version
#   IMAGE    the installer image, present on both machines or pullable there
# Environment: KCP (management kubeconfig), PULL_SECRET and JOB_NAMESPACE
# (lib.sh), TIMEOUT (seconds from the handover to all nodes Ready; 600).
# Afterwards the old machine keeps everything it had, stopped: once the
# cluster is seen to be well, "IMAGE control-plane undo" there removes it.
# Back, before that: give the name back (SiteNetwork, names), "control-plane
# resume" on the old machine, "control-plane undo" on the new one.
set -euo pipefail
: "${KCP:=/home/server/rl/management/runtime/kcp-admin.kubeconfig}"
K=$1 TO=$2 IMAGE=$3
. "$(dirname "$0")/lib.sh"
k() { kubectl --kubeconfig "$K" "$@"; }
mgmt() { kubectl --kubeconfig "$KCP" "$@"; }

from=$(k get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[0].metadata.name}')
address() { k get node "$1" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}'; }
old=$(address "$from") new=$(address "$TO")
configuration=$(k -n kube-system get configmap kubeadm-config -o jsonpath='{.data.ClusterConfiguration}')
setting() { echo "$configuration" | sed -n "s/^ *$1: *//p" | tr -d '"'; }
name=$(setting controlPlaneEndpoint) name=${name%:*} pods=$(setting podSubnet) services=$(setting serviceSubnet)
nodes=$(k get nodes -o name | grep -v -x "node/$from")
stamp "$name: $from ($old) -> $TO ($new); pods $pods, Services $services"

# Everything that can refuse does so while the old control plane runs.
names=$(mgmt -n station-system get sitenetwork default -o jsonpath='{range .spec.names[*]}{.name}{"\n"}{end}')
index=$(echo "$names" | grep -n -x -F "$name" | cut -d: -f1) || fail "the site network does not declare $name (SiteNetwork default, spec.names): the nodes could not be told where it goes. Nothing was changed"

# The new one first: it waits for the snapshot, then for the name.
k -n "$NS" delete job "control-plane-to-$TO" --ignore-not-found >/dev/null
node_job k "control-plane-to-$TO" "$TO" rlark-control-plane control-plane control-plane <<ENV
- {name: RLARK_DETACH, value: "yes"}
- {name: CONTROL_PLANE_NAME, value: "$name"}
- {name: POD_SUBNET, value: "$pods"}
- {name: SERVICE_SUBNET, value: "$services"}
- {name: FROM_CONTROL_PLANE, value: "$old"}
ENV
job_failed() { [[ $(k -n "$NS" get job "$1" -o jsonpath='{.status.failed}') -ge 1 ]]; }
passed() { [[ $(k -n "$NS" logs "job/control-plane-to-$TO") == *"pre-flight passed"* ]]; }
answered() { passed || job_failed "control-plane-to-$TO"; }
wait_seconds 480 answered || true
passed || { k -n "$NS" logs "job/control-plane-to-$TO" --tail=8 >&2 || true; fail "$TO has not passed its pre-flight: $from goes on as the control plane"; }
# The old one is not waited for: its Job's first act is to stop the API this would ask.
k -n "$NS" delete job "control-plane-from-$from" --ignore-not-found >/dev/null
node_job k "control-plane-from-$from" "$from" rlark-control-plane control-plane control-plane handover <<ENV
- {name: RLARK_DETACH, value: "yes"}
- {name: SUCCESSOR, value: "$TO"}
ENV
started=$(date +%s)
stamp "$from hands over; $TO waits for its snapshot"
# One call without an answer may be the network's: the API has stopped after 15 in a row.
unanswered=0
while (( unanswered < 15 )); do
  sleep 2
  if ! api_ready k; then unanswered=$((unanswered + 1)); continue; fi
  unanswered=0
  if job_failed "control-plane-from-$from"; then
    k -n "$NS" logs "job/control-plane-from-$from" --tail=8 >&2 || true
    fail "$from did not hand over; $name stays with it"
  fi
  if (( $(date +%s) - started > 300 )); then
    k -n "$NS" delete job "control-plane-from-$from" --ignore-not-found >/dev/null
    fail "the API at $from still answers 5 min after its handover was started. Its Job is deleted and $name stays with it; whether a handover still runs there is in $from: /var/lib/rlark/bootstrap/control-plane.log"
  fi
done
stamp "the API at $from has stopped; the site network is told that $name is $new"
mgmt -n station-system patch sitenetwork default --type=json -p "[{\"op\": \"test\", \"path\": \"/spec/names/$((index - 1))/name\", \"value\": \"$name\"}, {\"op\": \"replace\", \"path\": \"/spec/names/$((index - 1))/address\", \"value\": \"$new\"}]" >/dev/null ||
  fail "the site network was not told: give $name the address $new (SiteNetwork default, spec.names), the nodes look for the control plane at $old until then"
nodes_ready() { api_ready k && k wait --for=condition=Ready "node/$TO" $nodes --timeout=10s; }
wait_seconds $(( started + ${TIMEOUT:-600} - $(date +%s) )) nodes_ready ||
  fail "the nodes are not Ready under $TO after ${TIMEOUT:-600} s. On $TO and on $from: /var/lib/rlark/bootstrap/control-plane.log. Back: give $name the address $old again, \"control-plane resume\" on $from, \"control-plane undo\" on $TO"
stamp "the nodes are Ready under $TO $(( $(date +%s) - started )) s after the handover began"
k get nodes -o wide
echo "$from keeps what it had, stopped. When the cluster is seen to be well: \"$IMAGE control-plane undo\" on $from."

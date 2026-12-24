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
# (lib.sh), TIMEOUT (seconds from the handover to all nodes Ready; 600),
# SYSTEM_RESERVED_MEMORY and SYSTEM_RESERVED_CPU (control-plane.sh) for a machine
# that is to keep more or less than its default. Whether the new control plane
# runs the cluster's work too (WORKLOADS) is as on the old one: by its taint.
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
address() { k get node "$1" -o jsonpath='{.status.addresses[?(@.type=="InternalIP")].address}'; }
# setting NAME: a value of the cluster's kubeadm configuration.
setting() { echo "$configuration" | sed -n "s/^ *$1: *//p" | tr -d '"'; }

# say_plan: what moves where, and what each machine gives Kubernetes.
say_plan() {
  local offered
  offered=$(k get node "$from" -o jsonpath='{.status.allocatable.cpu} of {.status.capacity.cpu} CPUs, '\
'{.status.allocatable.memory} of {.status.capacity.memory} memory')
  stamp "$name: $from ($old) -> $TO ($new); pods $pods, Services $services"
  stamp "the control plane runs the cluster's work too: $workloads, as now. $from gives Kubernetes $offered; $TO keeps" \
    "for its system ${SYSTEM_RESERVED_MEMORY:-the default memory} and ${SYSTEM_RESERVED_CPU:-the default} CPUs for a" \
    "machine of its size"
}

# start_successor: the new one goes first: it passes its pre-flight, then waits
# for the snapshot, then for the name.
start_successor() {
  k -n "$NS" delete job "$to_job" --ignore-not-found >/dev/null
  node_job k "$to_job" "$TO" rlark-control-plane control-plane control-plane <<ENV
- {name: RLARK_DETACH, value: "yes"}
- {name: CONTROL_PLANE_NAME, value: "$name"}
- {name: POD_SUBNET, value: "$pods"}
- {name: SERVICE_SUBNET, value: "$services"}
- {name: FROM_CONTROL_PLANE, value: "$old"}
- {name: WORKLOADS, value: "$workloads"}
- {name: SYSTEM_RESERVED_MEMORY, value: "${SYSTEM_RESERVED_MEMORY:-}"}
- {name: SYSTEM_RESERVED_CPU, value: "${SYSTEM_RESERVED_CPU:-}"}
ENV
  wait_seconds 480 answered || true
  if ! passed; then
    job_log_end k "$to_job"
    fail "$TO has not passed its pre-flight: $from goes on as the control plane"
  fi
}
passed() { [[ $(k -n "$NS" logs "job/$to_job") == *"pre-flight passed"* ]]; }
answered() { passed || job_failed k "$to_job"; }

# start_handover: the old one is not waited for: its Job's first act is to stop
# the API this would ask.
start_handover() {
  k -n "$NS" delete job "$from_job" --ignore-not-found >/dev/null
  node_job k "$from_job" "$from" rlark-control-plane control-plane control-plane handover <<ENV
- {name: RLARK_DETACH, value: "yes"}
- {name: SUCCESSOR, value: "$TO"}
ENV
}

# wait_for_api_to_stop: until the old control plane's API has stopped. One call
# without an answer may be the network's: it has stopped after 15 in a row.
wait_for_api_to_stop() {
  local unanswered=0
  while (( unanswered < 15 )); do
    sleep 2
    if ! api_ready k; then unanswered=$((unanswered + 1)); continue; fi
    unanswered=0
    if job_failed k "$from_job"; then
      job_log_end k "$from_job"
      fail "$from did not hand over; $name stays with it"
    fi
    if (( $(date +%s) - started > 300 )); then
      k -n "$NS" delete job "$from_job" --ignore-not-found >/dev/null
      fail "the API at $from still answers 5 min after its handover was started. Its Job is deleted and $name stays" \
        "with it; whether a handover still runs there is in $from: $LOG"
    fi
  done
}

# give_name INDEX: the site network's name number INDEX (from 0), which must still be $name, is at the new machine.
give_name() {
  mgmt -n station-system patch sitenetwork default --type=json -p "[
    {\"op\": \"test\", \"path\": \"/spec/names/$1/name\", \"value\": \"$name\"},
    {\"op\": \"replace\", \"path\": \"/spec/names/$1/address\", \"value\": \"$new\"}]" >/dev/null ||
    fail "the site network was not told: give $name the address $new (SiteNetwork default, spec.names), the nodes look" \
      "for the control plane at $old until then"
}
nodes_ready() { api_ready k && k wait --for=condition=Ready "node/$TO" $nodes --timeout=10s; }

LOG=/var/lib/rlark/bootstrap/control-plane.log
from=$(k get nodes -l node-role.kubernetes.io/control-plane -o jsonpath='{.items[0].metadata.name}')
to_job=control-plane-to-$TO from_job=control-plane-from-$from
old=$(address "$from") new=$(address "$TO")
configuration=$(k -n kube-system get configmap kubeadm-config -o jsonpath='{.data.ClusterConfiguration}')
name=$(setting controlPlaneEndpoint) name=${name%:*}
pods=$(setting podSubnet) services=$(setting serviceSubnet)
nodes=$(k get nodes -o name | grep -v -x "node/$from")
# A control plane without the taint runs its cluster's work: so does the one that takes over.
tainted=$(control_plane_taint k "$from")
workloads=yes
if [[ -n $tainted ]]; then workloads=no; fi
say_plan

# Everything that can refuse does so while the old control plane runs.
names=$(mgmt -n station-system get sitenetwork default -o jsonpath='{range .spec.names[*]}{.name}{"\n"}{end}')
line=$(echo "$names" | grep -n -x -F "$name" | cut -d: -f1) ||
  fail "the site network does not declare $name (SiteNetwork default, spec.names): the nodes could not be told where" \
    "it goes. Nothing was changed"
start_successor
start_handover
started=$(date +%s)
stamp "$from hands over; $TO waits for its snapshot"
wait_for_api_to_stop
stamp "the API at $from has stopped; the site network is told that $name is $new"
give_name $((line - 1))
wait_seconds $(( started + ${TIMEOUT:-600} - $(date +%s) )) nodes_ready ||
  fail "the nodes are not Ready under $TO after ${TIMEOUT:-600} s. On $TO and on $from: $LOG. Back: give $name the" \
    "address $old again, \"control-plane resume\" on $from, \"control-plane undo\" on $TO"
stamp "the nodes are Ready under $TO $(( $(date +%s) - started )) s after the handover began"
k get nodes -o wide
echo "$from keeps what it had, stopped. When the cluster is seen to be well: \"$IMAGE control-plane undo\" on $from."

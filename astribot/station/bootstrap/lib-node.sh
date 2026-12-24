#!/bin/sh
# What a Node says of itself, asked by KUBECTL, the caller's command for its cluster. Sourced by install.sh
# and control-plane.sh on the machine, and by the scripts of ../hack where the cluster is administered from.

# READY: whether it is Ready (jsonpath).
READY='{.status.conditions[?(@.type=="Ready")].status}'
# node_ready KUBECTL NODE: NODE reports itself Ready.
node_ready() { [ "$($1 get node "$2" -o jsonpath="$READY")" = True ]; }
# control_plane_taint KUBECTL NODE: the effect of the taint that keeps a cluster's work off its control plane, or nothing.
control_plane_taint() {
  $1 get node "$2" -o jsonpath='{.spec.taints[?(@.key=="node-role.kubernetes.io/control-plane")].effect}'
}

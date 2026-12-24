#!/bin/sh
# control-plane.sh: the machine leaves the cluster it is a node of. Sourced by control-plane.sh.

# drain_from_old_cluster NODE: NODE, this machine, cordoned, and its pods asked to go. A kubelet
# may evict the pods of its own node. DaemonSet and static pods end with the node;
# a pod that will not leave in two minutes does too.
drain_from_old_cluster() {
  old cordon "$1" >/dev/null
  old_pods "$1" | while read -r namespace pod kind; do
    old create --raw "/api/v1/namespaces/$namespace/pods/$pod/eviction" -f - >/dev/null 2>&1 <<EVICTION || true
{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":"$pod","namespace":"$namespace"}}
EVICTION
  done
  drained() { [ -z "$(old_pods "$1")" ]; }
  wait_for 60 2 drained "$1" || true
  stamp "$1 is cordoned and drained in its cluster; $(old_pods "$1" | grep -c . || true) pods would not leave"
}
# old_pods NODE: the pods on NODE that go elsewhere when it leaves.
old_pods() {
  old get pods -A --field-selector "spec.nodeName=$1" \
    -o jsonpath='{range .items[*]}{.metadata.namespace} {.metadata.name} {.metadata.ownerReferences[0].kind}{"\n"}{end}' |
    grep -v -E ' (DaemonSet|Node)$' || true
}

# prepare_to_leave SOCKET: what must be done while the machine is still a node: what makes it one is
# kept, and its pods go. Done once: a run that finds "leaving" goes on from there.
prepare_to_leave() {
  echo "$1" > "$S/socket"
  dirname "$kubelet" > "$S/old-bin"
  if takes_over_own_cluster; then
    # That control plane is handed over and answers nobody, and the node and
    # its pods are in the snapshot. What is this node's own in its kubelet
    # configuration is in its drop-ins, which stay.
    : > "$S/kubelet-overrides.yaml"
    keep_old_cluster "$OLD"
    touch "$S/took-over"
  else
    # What this node's kubelet configuration has that its cluster's does not
    # (swap handling, a CPU policy) is the machine's own and goes along.
    own_kubelet_settings old "$S/old-cluster-kubelet.yaml" "$S/kubelet-overrides.yaml"
    drain_from_old_cluster "$node"
    keep_old_cluster "$OLD"
  fi
  touch "$S/leaving"
}

# leave SOCKET: a node of another cluster is drained there, with its kubelet's credentials,
# and leaves it: its pods, the kubelet's state and the CNI configuration go; the
# container runtime (at SOCKET), its images, docker, drivers and the tunnel stay, and nothing is
# restarted. What made it a node is kept for undo. This serves a machine that is a
# worker of one cluster and becomes the control plane of another (a workstation of the
# office cluster taking a robot cluster's), and the takeover of its own cluster's
# control plane (takes_over_own_cluster).
leave() {
  if [ ! -e "$S/leaving" ]; then
    # A machine that is no node has nothing to leave; one where kubeadm init was started is a node of its own cluster.
    if [ ! -e $K/kubelet.conf ] || [ -e "$S/init-started" ]; then return 0; fi
    prepare_to_leave "$1"
  fi
  kubeadm=$(cat "$S/old-bin")/kubeadm
  [ -x "$kubeadm" ] || kubeadm=$B/bin/kubeadm
  kube_reset "$kubeadm" "$1" "$S/reset.log"
  date > "$S/left"
  rm -f "$S/leaving"
  changed=left
  if [ -e "$S/took-over" ]; then
    stamp "no longer a worker of its cluster, whose control plane it takes over; runtime $1 and its images are kept"
    return 0
  fi
  stamp "left the old cluster; runtime $1 and its images are kept. Its Node object $node stays there, cordoned," \
    "until an administrator of that cluster removes it (kubectl delete node $node); undo needs it gone only if the" \
    "name is given to another machine"
}

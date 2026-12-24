#!/bin/sh
# Second half of the node bootstrap; station-bootstrap runs it as a host
# process with the answer of Station API in the environment. Order matters:
# the tunnel comes first: the site's names, the control plane's among them, come with it,
# and a node of a cluster whose control plane is on the tunnel registers with its tunnel address.
#
# Leaves on the machine:
#   /opt/rlark/bin                      kubeadm, kubelet, kubectl, station-gateway, containerd, its shim, ctr, runc
#   rlark-station-gateway.service       the tunnel, started before the kubelet on every boot
#   /etc/rlark/station                  bootstrap.json, the document the machine was admitted with; station-api.json and
#                                       ca.crt, where the tunnel service asks for the document of now with the machine's key
#   containerd-fleet.service            the bundle's containerd, for the kubelet (the machine's docker, if it has one, is not touched)
#   kubelet.service                     reads drop-ins from /etc/kubernetes/kubelet.conf.d
#   /etc/hosts                          the site's names, kept by the tunnel service (lines ending in "# rlark names")
#   /etc/rlark/station/resolv.conf      the site's name servers, likewise, for the kubelet to give to pods
#   /var/lib/rlark/volumes/NAME.img     the node's volumes (NODE_VOLUMES, else the ones it kept), each mounted at its
#                                       path by a mount unit before the runtime and the kubelet start (lib-volumes.sh)
# and on its Node the annotations rlark.io/node-install-spec, -state and rlark.io/node-volumes (lib.sh).
set -eu
. /var/lib/rlark/bootstrap/lib.sh
. "$B/lib-tunnel.sh"
. "$B/lib-runtime.sh"
. "$B/lib-volumes.sh"
. "$B/lib-kubelet.sh"
SOCKET=/run/containerd-fleet/containerd.sock
# The site settings this node is installed from; what is this node's alone
# (name, tunnel address, labels) is not among them.
SETTINGS="worker api=$JOIN_API_SERVER interface=$TUNNEL_INTERFACE"
API_HOST=${JOIN_API_SERVER%:*}
OLD=$B/old-cluster
KUBELET_CONF=/etc/kubernetes/kubelet.conf

# not_a_control_plane WHY: a cluster's control plane does not leave it.
not_a_control_plane() { [ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ] || fail "$1"; }

# clear_leftover: a machine that kept the installation of a node that is no more
# (the node was removed, or its cluster is gone) has it cleared; one whose
# cluster still has its node is left alone: it is removed there first.
clear_leftover() {
  [ -e $KUBELET_CONF ] || [ -e /etc/kubernetes/bootstrap-kubelet.conf ] || return 0
  not_a_control_plane "this machine is a cluster's control plane; it does not join another cluster"
  if [ -e $KUBELET_CONF ]; then
    as_old_node() { timeout 20 "$B"/bin/kubectl --kubeconfig $KUBELET_CONF "$@" 2>/dev/null; }
    old=$(as_old_node auth whoami -o jsonpath='{.status.userInfo.username}' || true)
    old=${old#system:node:}
    if [ -n "$old" ] && as_old_node get node "$old" >/dev/null; then
      fail "this machine is still node $old of the cluster at $(sed -n 's/^ *server: *//p' $KUBELET_CONF | head -1); remove that node first"
    fi
  fi
  kube_reset "$B"/bin/kubeadm "$(runtime_endpoint)" "$B"/reset.log \
    "kubeadm reset of the installation left on this machine"
  stamp "cleared the installation of node ${old:-unknown} left on this machine: its cluster has no such node or cannot be reached"
}

# leave_old_cluster: a machine that is a node already leaves its cluster
# (RLARK_MIGRATE, set by migrate-node.sh's Job). It keeps its container runtime,
# and with it the images it has, and its WireGuard key, and with that its tunnel
# address. What makes it a node of the old cluster is kept: if it does not become
# a node of the new one, it goes back by itself (back_to_old_cluster).
leave_old_cluster() {
  [ -e $KUBELET_CONF ] || return 0
  not_a_control_plane "this node is its cluster's control plane: the cluster would end with it. A control plane moves to another machine with its cluster (control-plane, FROM_SNAPSHOT), not into another cluster"
  SOCKET=$(kubelet_socket)
  # While the machine is still a node of its cluster: a kernel without the
  # modules is no reason to leave it.
  kernel
  keep_old_cluster
  # Before the reset: it stops the kubelet, and one that fails half-way leaves no node.
  trap back_to_old_cluster EXIT
  kube_reset "$B"/bin/kubeadm "$SOCKET" "$B"/reset.log
  KEEP_RUNTIME=1
  stamp "left the old cluster; runtime $SOCKET and its images are kept"
}
back_to_old_cluster() {
  code=$?
  [ $code != 0 ] || return 0
  trap - EXIT
  echo "$(date +%T) the move failed; back to the old cluster" >&2
  # In a subshell: a reset that fails is reported, and the old cluster comes back all the same.
  (kube_reset "$B"/bin/kubeadm "$SOCKET" "$B"/reset-back.log "kubeadm reset of the failed join") || true
  restore_old_cluster
  echo "$(date +%T) the old kubelet is started with its old identity; what failed is in $B/install.log" >&2
  exit $code
}

install_programs() {
  install -d /opt/rlark/bin /opt/cni/bin /etc/rlark/station /etc/kubernetes/kubelet.conf.d
  install -m 755 "$B"/bin/* /opt/rlark/bin/
  cp -n "$B"/cni/* /opt/cni/bin/
}

# install_tunnel: the tunnel as a host service (lib-tunnel.sh), and a peer that answers
# through it. The document Station API has just given this machine is the one it
# runs on: what an agent stored while the machine was a node before is older, and
# would be preferred (a machine that joins again kept the names of that time, and
# looked for its control plane where it no longer was).
install_tunnel() {
  rm -f /run/station-network/config.json /var/lib/station/wg/last-applied.json
  tunnel_of_before "$TUNNEL_ADDRESS"
  tunnel_service
  # The peers learn this machine's key from their agents and gateways; Station
  # API says from their reports how far it has gone, and when it will not.
  station-gateway --config /etc/rlark/station/bootstrap.json --await-peers ||
    fail "no peer has answered through the tunnel: station-gateway --config /etc/rlark/station/bootstrap.json --status"
  tunnel_address_is "$TUNNEL_ADDRESS"
  stamp "tunnel up: $TUNNEL_ADDRESS on $TUNNEL_INTERFACE"
}

# hold_for_vendor: a machine its vendor holds stops here. The vendor's software
# may want every CPU for itself (an S1U's teleoperation makes exclusive cpusets of
# them all, which fails while a kubelet has cpusets, and a kubelet fails while they
# are), so no kubelet runs and what one left is taken away. The mark keeps the
# tunnel service's self-repair off the machine's own network.
hold_for_vendor() {
  if [ "${RLARK_HOLDER:-}" != vendor ]; then
    rm -f /etc/tmpfiles.d/rlark-held.conf /run/rlark/in-use/vendor
    return 0
  fi
  systemctl disable --now kubelet containerd-fleet >/dev/null 2>&1 || true
  find /sys/fs/cgroup -depth -type d -path '*/kubepods.slice*' -exec rmdir {} + 2>/dev/null || true
  cat > /etc/tmpfiles.d/rlark-held.conf <<HELD
d /run/rlark/in-use 0755
f /run/rlark/in-use/vendor 0644 - - - the vendor holds this machine
HELD
  systemd-tmpfiles --create /etc/tmpfiles.d/rlark-held.conf
  stamp "held by the vendor: the tunnel is up and nothing else runs"
  exit 0
}

# install_runtime: a containerd for the kubelet, with the images a node needs
# before it can pull anything.
install_runtime() {
  [ -n "${KEEP_RUNTIME:-}" ] || { kernel; own_runtime; }
  registry
  import_images "$B"/images
  stamp "container runtime ready, $(ls "$B"/images/*.tar | wc -l) image archives imported"
}

# api_resolves: a node joins at the control plane's name, which the tunnel
# service has written into /etc/hosts from the site's names: the control plane
# can move to another machine or network without any node's certificates or
# kubeconfig changing. (An address needs no name.)
api_resolves() {
  case $API_HOST in *[a-z]*) getent hosts "$API_HOST" >/dev/null ;; esac
}

# join_configuration: kubeadm's. The node registers with the address it reaches
# its cluster's API from (lib-tunnel.sh, node_address), its labels and taints.
join_configuration() {
  cat <<JOIN
apiVersion: kubeadm.k8s.io/v1beta4
kind: JoinConfiguration
discovery:
  bootstrapToken:
    apiServerEndpoint: "$JOIN_API_SERVER"
    token: "$JOIN_TOKEN"
    caCertHashes: ["$JOIN_CA_HASH"]
nodeRegistration:
  name: "$NODE_NAME"
  criSocket: unix://$SOCKET
  ignorePreflightErrors: [Swap, FileExisting-conntrack, FileExisting-socat${preflight:+, $preflight}]
  kubeletExtraArgs:
  - {name: node-ip, value: "$NODE_ADDRESS"}
  - {name: node-labels, value: "${NODE_LABELS:+$NODE_LABELS,}station.rlark.io/network=host"}
JOIN
  [ -n "$NODE_TAINTS" ] || { echo "  taints: []"; return 0; }
  echo "  taints:"
  for taint in $(echo "$NODE_TAINTS" | tr ',' ' '); do
    pair=${taint%:*}
    key=${pair%%=*}
    value=${pair#"$key"}
    echo "  - {key: \"$key\", value: \"${value#=}\", effect: \"${taint##*:}\"}"
  done
}

join() {
  NODE_ADDRESS=$(node_address "$API_HOST")
  [ -n "$NODE_ADDRESS" ] || fail "this machine has no route to its cluster's API $API_HOST"
  stamp "the node's address: $NODE_ADDRESS (the one it reaches its cluster's API $API_HOST from)"
  join_configuration > "$B"/join.yaml
  if ! kubeadm join --config "$B"/join.yaml > "$B"/join.log 2>&1; then
    tail -20 "$B"/join.log >&2
    # A join that fails half-way leaves files that make the next try fail before it starts: they go with it.
    kubeadm reset -f --cri-socket unix://$SOCKET >/dev/null 2>&1 || true
    fail "kubeadm join"
  fi
  stamp "joined $JOIN_API_SERVER as $NODE_NAME"
}

# joined_ready: readiness, boot identity and UID from the same Node read: the
# installer that joined is the only process that can attest what it joined.
joined_ready() {
  observation=$(kubectl --kubeconfig $KUBELET_CONF get node "$NODE_NAME" \
    -o jsonpath='{.metadata.uid}{" "}{.status.nodeInfo.bootID}{" "}{.status.conditions[?(@.type=="Ready")].status}')
  case "$observation" in *" $boot_id True") ;; *) return 1 ;; esac
}
confirm_ready() {
  boot_id=$(cat /proc/sys/kernel/random/boot_id)
  if ! wait_for 90 2 joined_ready; then
    node_install "$SETTINGS" "not Ready 3 min after its join" || true
    fail "the node is registered but not Ready after 3 min: kubectl describe node $NODE_NAME"
  fi
  printf 'RLARK_JOIN_NODE_UID %s %s\n' "$NODE_NAME" "${observation%% *}"
  stamp "node Ready"
  node_install "$SETTINGS" ok
}

modprobe wireguard || fail "the kernel has no wireguard module"
[ -n "$NODE_VOLUMES" ] || NODE_VOLUMES=$(volumes_kept)
disk 10
[ -n "${RLARK_MIGRATE:-}" ] || clear_leftover
leave_old_cluster
# Before anything is written where the volumes go.
volumes
install_programs
install_tunnel
hold_for_vendor
install_runtime
kubelet_unit
preflight=$(cgroup_v1)
api_resolves ||
  fail "this machine cannot resolve $API_HOST, the name of its cluster's control plane: it is not among the names its site network gave it (SiteNetwork, names)"
join
confirm_ready
rm -rf "$B"/images "$B"/join.yaml
echo "Done. Nothing else is needed on this machine."

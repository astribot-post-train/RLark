#!/bin/sh
# Makes this machine the control plane of a cluster; station-bootstrap runs it
# as a host process. One command, by a person with sudo, on the machine:
#
#   sudo docker run --rm --privileged --net=host --pid=host -e CONTROL_PLANE_NAME=cp.<cluster-id>.rlark.internal \
#     -e POD_SUBNET=... -e SERVICE_SUBNET=... IMAGE control-plane
#
# It asks Station API for nothing and carries no credential. Run again, it
# goes on where an earlier run stopped, and changes nothing on a machine that
# is finished. "IMAGE control-plane check" runs the pre-flight alone and
# changes nothing. "IMAGE control-plane undo" takes the control plane away
# again and puts the machine back into the cluster it had left.
#
# A cluster's control plane moves to another machine with the cluster:
#   on the machine it leaves   IMAGE control-plane handover   with SUCCESSOR=<node>: no more writes, a last snapshot,
#                                                             everything stopped; the snapshot and the cluster's keys
#                                                             are given to that node's kubelet, and to nobody else
#   on the machine it goes to  IMAGE control-plane            with FROM_CONTROL_PLANE=<the old one's tunnel address>,
#                                                             on that node, a worker of the cluster: it takes the
#                                                             snapshot and goes on from there; the site network is
#                                                             to give the name its address (SiteNetwork, names)
#   on the machine it leaves   IMAGE control-plane undo       once the nodes are Ready under the new one
# Until that undo, "IMAGE control-plane resume" on the old machine (after undo
# on the new one, and the name given back) takes up where handover stopped.
#
# The steps are the calls at the end of this file, each described at its function. The
# pre-flight (control-plane-preflight.sh) makes every refusal before anything is changed.
#
# What a run leaves for a later one, for handover, resume and undo, in /var/lib/rlark/control-plane ($S):
#   name, snapshot-dir      CONTROL_PLANE_NAME and ETCD_SNAPSHOT_DIR
#   socket, images          the runtime the kubelet uses, and the bundle whose images it was given
#   leaving, left           the machine is leaving its old cluster; it has left it
#   old-cluster, old-bin    what made it a node there (lib.sh, keep_old_cluster), and its kubelet's directory
#   took-over               the cluster it left is the one whose control plane it takes over
#   kubelet-overrides.yaml  the settings of its own its kubelet had there
#   init-started            kubeadm init was started: a run that finds this without "initialized" starts it over
#   initialized, cluster    kubeadm init is done, and what the control plane was made with (made_with)
#   from-snapshot           the snapshot etcd was made from
#   restart-network         kube-proxy and Calico still hold the old control plane's address
#   manifests               the manifests as they were applied last
#   held                    the static pods a handover took from the kubelet
#   handed-over             when it was handed over; last-snapshot is what the snapshot service said then
#
# What a step leaves in the shell for the ones after it:
#   ADDRESS                 the machine's tunnel address (preflight_tunnel)
#   SOCKET                  the runtime the kubelet uses (preflight_runtime; own_runtime where there was none)
#   preflight               the check kubeadm is to skip on this machine (install_kubelet)
#   spec                    what the node says it was installed from (annotations)
#   changed                 what the run changed last
#
# Nothing of the control plane knows the machine by an address of its own
# network: the machine can be carried to another network, and comes back as
# the same control plane when its tunnel does. The machine's swap, its docker,
# its GPU and what runs outside Kubernetes are not touched or restarted.
#
# Parameters (environment):
#   CONTROL_PLANE_NAME      required: the name every node reaches the API at
#   POD_SUBNET, SERVICE_SUBNET   required
#   NODE_NAME               this node's name (the one it has, else the hostname)
#   TUNNEL_INTERFACE        st-wg0
#   TUNNEL_ADDRESS          the address this machine was admitted with by a code (join.go), whose document is
#                           bootstrap.json: the tunnel of an earlier membership goes once the machine
#                           has left its old cluster. Without it, the machine's tunnel is the one it has
#   POD_MTU                 1360
#   WORKLOADS               yes: the machine runs its cluster's work too (a new site's first machine, its
#                           GPUs the site's): no control-plane taint, and the reservations below default to
#                           what the system needs; otherwise it runs the control plane only
#   SYSTEM_RESERVED_MEMORY  what Kubernetes may never take (Gi or Mi; all but the 10 Gi the control plane may
#                           use, or with WORKLOADS 16 Gi, an eighth of a smaller machine)
#   SYSTEM_RESERVED_CPU     likewise, in CPUs (all but 4, or with WORKLOADS 4, a quarter of a smaller machine)
#   ETCD_SNAPSHOT_DIR       /var/backups/rlark-etcd; ETCD_SNAPSHOT_KEEP 14
#   NODE_VOLUMES            the machine's volumes, "NAME=SIZE:PATH,..." (lib-volumes.sh), made before its runtime
#   FROM_CONTROL_PLANE      the tunnel address of the control plane that was
#                           handed over to this node: its snapshot is taken from it
#   FROM_SNAPSHOT           a directory written by another control plane's
#                           snapshot service (etcd-*.db and pki.tar): this
#                           machine takes that control plane's place
# What it replaces or removes is kept under /var/backups/rlark-control-plane.
set -eu
. /var/lib/rlark/bootstrap/lib.sh
. "$B/lib-tunnel.sh"
. "$B/lib-runtime.sh"
. "$B/lib-volumes.sh"
. "$B/lib-kubelet.sh"
. "$B/lib-etcd.sh"
. "$B/control-plane-preflight.sh"
. "$B/control-plane-leave.sh"
. "$B/control-plane-init.sh"
. "$B/control-plane-cluster.sh"
export PATH="/opt/rlark/bin:$PATH"
S=/var/lib/rlark/control-plane K=/etc/kubernetes
# Where the snapshot of the control plane handed over to this node is put.
HANDOVER=/var/lib/rlark/control-plane-handover
OLD=$S/old-cluster
# Empty at the end of one that found everything as it is to be.
changed=
: "${WORKLOADS:=no}" "${TUNNEL_INTERFACE:=st-wg0}" "${POD_MTU:=1360}"
: "${ETCD_SNAPSHOT_DIR:=/var/backups/rlark-etcd}" "${ETCD_SNAPSHOT_KEEP:=14}"
name=${CONTROL_PLANE_NAME:-}
VERSION=$("$B/bin/kubeadm" version -o short)
adm() { kubectl --kubeconfig $K/admin.conf "$@"; }
# The cluster the machine is a node of, asked as its kubelet.
old() { "$B/bin/kubectl" --kubeconfig $K/kubelet.conf "$@"; }
initialized() { [ -e "$S/initialized" ]; }
node=$(node_name)
NODE_NAME=${NODE_NAME:-$node}
kubelet=$(kubelet_binary)
# What the control plane was made with: running this again does not change it.
made_with() { echo "name=$name pods=$POD_SUBNET services=$SERVICE_SUBNET address=$ADDRESS node=$NODE_NAME"; }
# The newest snapshot of a control plane's snapshot service in DIR.
newest_snapshot() { ls -1t "$1"/etcd-*.db 2>/dev/null | head -1; }
# trusts_ca_of DIR: the snapshots in DIR are of the cluster this machine is a node of.
trusts_ca_of() { [ -e $K/pki/ca.crt ] && tar -xOf "$1/pki.tar" pki/ca.crt 2>/dev/null | cmp -s - $K/pki/ca.crt; }
# snapshots_from: the directory of the snapshot this control plane is made from, if it takes another's place;
# own_cluster: yes when that is the control plane of the very cluster this machine is a node of. One that hands
# over gives its snapshot to a node of its own only: both ends show a certificate of the cluster's CA (one that is
# on the machine already is compared with it by preflight_handed_over).
snapshots_from=${FROM_SNAPSHOT:-} own_cluster=
if [ -n "${FROM_CONTROL_PLANE:-}" ]; then
  own_cluster=yes
  initialized || snapshots_from=$HANDOVER
elif [ -n "$snapshots_from" ] && trusts_ca_of "$snapshots_from"; then
  own_cluster=yes
fi
# cpu request, cpu limit, memory request and limit (Mi) of the four static
# pods: enough for a site of a hundred nodes, and no more than a workstation
# can give beside its desktop. The API server's watch caches grow when a whole
# site changes hands at once (every Node deleted and made again).
RESOURCES='kube-apiserver 250m 2 1024 6144
etcd 100m 1 384 1536
kube-controller-manager 100m 1 192 1024
kube-scheduler 50m 500m 96 512'

# tunnel_address: this machine's address in the site tunnel: the one a code admitted
# it with, else the interface's, or the one its document gives it.
tunnel_address() {
  [ -z "${TUNNEL_ADDRESS:-}" ] || { echo "$TUNNEL_ADDRESS"; return; }
  tunnel_ip | grep . && return 0
  for document in /var/lib/station/wg/last-applied.json /etc/rlark/station/bootstrap.json; do
    # The machine's own is the one with a prefix length; the names' have none.
    [ -s "$document" ] || continue
    tr -d ' \t\n' < "$document" | grep -o '"address":"[0-9.]*/' | head -1 | cut -d'"' -f4 | cut -d/ -f1 | grep . && return 0
  done
}
# tunnel_document: the document the machine's tunnel runs on: the one of the code that
# admitted it, else the first there is (station-gateway's order).
tunnel_document() {
  [ -z "${TUNNEL_ADDRESS:-}" ] || { echo /etc/rlark/station/bootstrap.json; return; }
  for document in /run/station-network/config.json /var/lib/station/wg/last-applied.json /etc/rlark/station/bootstrap.json; do
    [ ! -s "$document" ] || { echo "$document"; return; }
  done
}
# named_elsewhere: what the site network gives this control plane's name, if it is
# not this machine's address. The other nodes find the control plane by it: the
# name may be missing there still, not be elsewhere.
named_elsewhere() {
  tr -d ' \t\n' < "$(tunnel_document)" | grep -o '"names":\[[^]]*\]' |
    grep -o "{\"name\":\"$name\",\"address\":\"[0-9.]*\"}" |
    grep -v -F "\"$(tunnel_address | head -1)\"" || true
}
# handed_over_snapshot: the control plane that was handed over to this node gives it its
# last snapshot and the cluster's keys, for this node's kubelet certificate. It
# may be asked before it is handed over: this waits (move-control-plane.sh hands
# it over once the pre-flight has passed here).
handed_over_snapshot() {
  { [ -n "${FROM_CONTROL_PLANE:-}" ] && ! initialized; } || return 0
  fetched() {
    [ -e $HANDOVER/pki.tar ] ||
      "$B/station-bootstrap" snapshot-fetch "$FROM_CONTROL_PLANE:6444" "$name" $HANDOVER 2> "$B/handover.log"
  }
  wait_for 120 5 fetched ||
    fail "the control plane at $FROM_CONTROL_PLANE has not given this node its snapshot after 10 min ($(tail -1 "$B/handover.log")): it does once it is handed over to this node (control-plane handover with SUCCESSOR=$node)"
}

# install_tunnel: the bundle's programs, and the tunnel as a host service
# (lib-tunnel.sh) with the key and the configuration the machine has; its interface is
# not taken down in between.
install_tunnel() {
  install -d /opt/rlark/bin /opt/cni/bin
  for binary in "$B"/bin/*; do
    if ! cmp -s "$binary" "/opt/rlark/bin/$(basename "$binary")"; then
      install -m 755 "$binary" /opt/rlark/bin/
      changed=binaries
    fi
  done
  cp -n "$B"/cni/* /opt/cni/bin/
  # Admitted by a code: what an earlier membership computed is older than the code's
  # document, and would be preferred to it. It goes here, as in install.sh: until the
  # machine has left its old cluster, it reaches it over that tunnel.
  if [ -n "${TUNNEL_ADDRESS:-}" ]; then
    rm -f /run/station-network/config.json /var/lib/station/wg/last-applied.json
    tunnel_of_before "$TUNNEL_ADDRESS"
  fi
  tunnel_service
  "$B/bin/station-gateway" --config "$(tunnel_document)" --await-peers ||
    fail "no peer of the site tunnel that this machine dials has answered it: no node would reach a control plane here. station-gateway --config $(tunnel_document) --status"
  [ "$(tunnel_ip)" = "$ADDRESS" ] || fail "the tunnel service is running, but $TUNNEL_INTERFACE does not hold $ADDRESS: journalctl -u rlark-station-gateway"
}

# install_runtime: the runtime the machine has, or one of its own, with the bundle's images.
install_runtime() {
  kernel
  volumes
  [ -e "$S/socket" ] || { own_runtime; echo "$SOCKET" > "$S/socket"; }
  registry
  [ "$(cat "$S/images" 2>/dev/null)" != "$(cat "$B/tag")" ] || return 0
  import_images "$B/images"
  import_images "$B/images/control-plane"
  cat "$B/tag" > "$S/images"
  changed=images
  stamp "tunnel up ($ADDRESS on $TUNNEL_INTERFACE, a host service); the images of $VERSION are in the runtime at $SOCKET"
}

# install_kubelet: the bundle's kubelet, and what it leaves to everything that is not
# Kubernetes (SYSTEM_RESERVED_*).
install_kubelet() {
  kubelet_changed=
  kubelet_unit
  preflight=$(cgroup_v1)
  cat > "$B/20-rlark-control-plane.conf" <<CONF
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
systemReserved:
  cpu: "$SYSTEM_RESERVED_CPU"
  memory: $SYSTEM_RESERVED_MEMORY
CONF
  if update_file "$B/20-rlark-control-plane.conf" $K/kubelet.conf.d/20-rlark-control-plane.conf; then kubelet_changed=yes; fi
  # A kubelet that is running reads its unit and its drop-ins when it starts.
  [ -n "$kubelet_changed" ] || return 0
  changed=kubelet
  ! initialized || systemctl restart kubelet
}

# name_this_machine: the control plane's name, which this machine resolves by a line
# of its own and every other node by the site's names (SiteNetwork, names). (That line
# is the first; the site's line below it may still say the machine the control plane
# was handed over from.)
name_this_machine() {
  hosts_name "$ADDRESS" "$name"
  resolves_here() { [ "$(getent hosts "$name" | awk 'NR == 1 {print $1}')" = "$ADDRESS" ]; }
  wait_for 30 1 resolves_here ||
    fail "$name does not resolve to $ADDRESS on this machine ($(getent hosts "$name" || echo "not at all")): /etc/hosts, journalctl -u rlark-station-gateway"
}

case ${1:-} in
""|check) ;;
undo|handover|resume) . "$B/control-plane-lifecycle.sh"; "$1"; exit 0 ;;
*) fail "the arguments are check, undo, handover and resume" ;;
esac
preflight_settings
preflight_tunnel
preflight_resources
preflight_machine
preflight_passed
if [ "${1:-}" = check ]; then checked_only; exit 0; fi
handed_over_snapshot
install -d "$S" "$ETCD_SNAPSHOT_DIR"
echo "$name" > "$S/name"
echo "$ETCD_SNAPSHOT_DIR" > "$S/snapshot-dir"
leave
install_tunnel
install_runtime
install_kubelet
name_this_machine
kubeadm_init
api_up
manifests
snapshots
addresses
annotations
rlark_label
workloads_taint
rm -rf "$B/images"
if [ -z "$changed" ]; then
  echo "Nothing to do: this machine is the control plane at https://$name:6443 (Kubernetes $VERSION, node $NODE_NAME, installed from $spec). Nothing was changed."
else
  echo "Done: this machine is the control plane at https://$name:6443 (node $NODE_NAME, installed from $spec)."
  echo "A node joins at $name:6443 (NodeAdmission, apiServer) and resolves the name to $ADDRESS by its site's names (SiteNetwork, names)."
fi

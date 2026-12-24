#!/bin/sh
# Makes this machine the control plane of a cluster; station-bootstrap runs it
# as a host process. One command, by a person with sudo, on the machine:
#
#   sudo docker run --rm --privileged --net=host --pid=host -e CONTROL_PLANE_NAME=cp.<cluster-id>.rlark.internal \
#     -e POD_SUBNET=... -e SERVICE_SUBNET=... IMAGE control-plane
#
#   control-plane check      the pre-flight alone; changes nothing
#   control-plane undo       takes the control plane away and puts the machine back into the cluster it had left
#   control-plane handover   stops this control plane, for SUCCESSOR=<node> to take over with FROM_CONTROL_PLANE
#   control-plane resume     takes up where handover stopped, until undo
#
# Run again, it goes on where an earlier run stopped, and changes nothing on a machine that is finished. The
# parameters (environment) and the order of a move to another machine are in astribot/docs/install-join.md.
#
# The steps are the calls at the end of this file; the pre-flight (control-plane-preflight.sh) makes every refusal
# before anything is changed. The variables they share, and what a run leaves for a later one, are in
# control-plane-state.sh. What a run replaces or removes is kept under /var/backups/rlark-control-plane.
#
# Nothing of the control plane knows the machine by an address of its own network: carried to another network, it
# comes back as the same control plane when its tunnel does. The machine's swap, its docker, its GPU and what runs
# outside Kubernetes are not touched or restarted.
set -eu
. /var/lib/rlark/bootstrap/lib.sh
for part in mount-unit volume-image lib-node lib-own-node lib-old-cluster lib-tunnel lib-runtime lib-volumes lib-kubelet \
  lib-etcd control-plane-preflight control-plane-leave control-plane-init control-plane-cluster; do
  . "$B/$part.sh"
done
export PATH="/opt/rlark/bin:$PATH"
. "$B/control-plane-state.sh"

# install_tunnel: the tunnel as a host service (lib-tunnel.sh) with the key and the
# configuration the machine has; its interface is not taken down in between. Of a machine
# admitted by a code, the tunnel of before goes here and not earlier: until the machine has
# left its old cluster, it reaches it over that tunnel.
install_tunnel() {
  if [ -n "${TUNNEL_ADDRESS:-}" ]; then tunnel_of_before "$TUNNEL_ADDRESS"; fi
  tunnel_service
  "$B/bin/station-gateway" --config "$(tunnel_document)" --await-peers || fail_unanswered
  [ "$(tunnel_ip)" = "$ADDRESS" ] || fail "the tunnel service is running, but $TUNNEL_INTERFACE does not hold" \
    "$ADDRESS: journalctl -u rlark-station-gateway"
}

# install_runtime: the runtime the machine has, or one of its own ($S/socket says which), with the bundle's images.
install_runtime() {
  kernel
  volumes
  if [ ! -e "$S/socket" ]; then
    own_runtime
    echo $OWN_SOCKET > "$S/socket"
  fi
  local socket; socket=$(cat "$S/socket")
  registry "$socket"
  [ "$(cat "$S/images" 2>/dev/null)" != "$(cat "$B/tag")" ] || return 0
  import_images "$socket" "$B/images"
  import_images "$socket" "$B/images/control-plane"
  cat "$B/tag" > "$S/images"
  changed=images
  stamp "tunnel up ($ADDRESS on $TUNNEL_INTERFACE, a host service); the images of $VERSION are in the runtime at $socket"
}

# install_kubelet: the bundle's kubelet, and what it leaves to everything that is not
# Kubernetes (SYSTEM_RESERVED_*).
install_kubelet() {
  kubelet_changed=
  kubelet_unit
  kubelet_drop_in $KUBELET_CONF_D/20-rlark-control-plane.conf <<CONF
systemReserved:
  cpu: "$SYSTEM_RESERVED_CPU"
  memory: $SYSTEM_RESERVED_MEMORY
CONF
  # A kubelet that is running reads its unit and its drop-ins when it starts.
  [ -n "$kubelet_changed" ] || return 0
  changed=kubelet
  if initialized; then systemctl restart kubelet; fi
}

# hosts_name ADDRESS NAME: /etc/hosts holds the one line "ADDRESS NAME # rlark control-plane" (none without an
# address): a control plane's name must resolve on its own machine before any site network declares it. The file is
# written over in place, so it is never missing or empty in between.
hosts_name() {
  local line="${1:+$1 $2 # rlark control-plane}"
  [ "$(grep ' # rlark control-plane$' /etc/hosts)" != "$line" ] || return 0
  {
    grep -v ' # rlark control-plane$' /etc/hosts || true
    if [ -n "$line" ]; then echo "$line"; fi
  } > "$B/hosts"
  dd if="$B/hosts" of=/etc/hosts conv=notrunc 2>/dev/null && truncate -s "$(wc -c < "$B/hosts")" /etc/hosts
  changed=hosts
}

# name_this_machine: the control plane's name, which this machine resolves by a line
# of its own and every other node by the site's names (SiteNetwork, names). (That line
# is the first; the site's line below it may still say the machine the control plane
# was handed over from.)
name_this_machine() {
  hosts_name "$ADDRESS" "$name"
  resolves_here() { [ "$(getent hosts "$name" | awk 'NR == 1 {print $1}')" = "$ADDRESS" ]; }
  wait_for 30 1 resolves_here ||
    fail "$name does not resolve to $ADDRESS on this machine" \
      "($(getent hosts "$name" || echo "not at all")): /etc/hosts, journalctl -u rlark-station-gateway"
}

case ${1:-} in
""|check) ;;
undo|handover|resume) . "$B/control-plane-lifecycle.sh"; "$1"; exit 0 ;;
*) fail "the arguments are check, undo, handover and resume" ;;
esac
preflight_settings
preflight_tunnel
# Room for the images and etcd, which a small disk may lack with a fifth of it free.
initialized || disk 20 10
preflight_resources
preflight_machine
socket=$(runtime_socket)
preflight_runtime "$socket"
preflight_passed
if [ "${1:-}" = check ]; then checked_only; exit 0; fi
settings="control-plane name=$name pods=$POD_SUBNET services=$SERVICE_SUBNET interface=$TUNNEL_INTERFACE mtu=$POD_MTU"
settings="$settings reserved=$SYSTEM_RESERVED_CPU/$SYSTEM_RESERVED_MEMORY workloads=$WORKLOADS"
settings="$settings snapshots=$ETCD_SNAPSHOT_DIR/$ETCD_SNAPSHOT_KEEP"
spec=$(install_spec "$(settings_digest "$settings")")
handed_over_snapshot
install -d "$S" "$ETCD_SNAPSHOT_DIR"
echo "$name" > "$S/name"
echo "$ETCD_SNAPSHOT_DIR" > "$S/snapshot-dir"
leave "$socket"
install_programs
install_tunnel
install_runtime
socket=$(cat "$S/socket")
skipped_check=$(cgroup_v1)
install_kubelet
name_this_machine
kubeadm_init "$socket" "$skipped_check"
api_up
manifests
snapshots "$socket"
addresses
annotations "$settings" "$spec"
rlark_label
workloads_taint
rm -rf "$B/images"
if [ -z "$changed" ]; then
  echo "Nothing to do: this machine is the control plane at https://$name:6443 (Kubernetes $VERSION, node $NODE_NAME," \
    "installed from $spec). Nothing was changed."
else
  echo "Done: this machine is the control plane at https://$name:6443 (node $NODE_NAME, installed from $spec)."
  echo "A node joins at $name:6443 (NodeAdmission, apiServer) and resolves the name to $ADDRESS by its site's names" \
    "(SiteNetwork, names)."
fi

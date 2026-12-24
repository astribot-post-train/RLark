#!/bin/sh
# Upgrades this node's Kubernetes by one minor version; station-bootstrap runs
# it as a host process from a Job that upgrade-cluster.sh pins to the node.
#   PHASE=certs     reissue control-plane certs lacking a node address (upgrade-certs.sh)
#   PHASE=images    import and pin this version's images (phase_images)
#   PHASE=control   run kubeadm upgrade apply/node (upgrade-control.sh)
#   PHASE=runtime   bring containerd-fleet to the bundle's version (phase_runtime)
#   PHASE=kubelet   replace kubelet/kubectl behind a rollback watchdog (upgrade-kubelet.sh)
#   PHASE=confirm   disarm watchdog and apply bundle settings/annotations (phase_confirm)
#   PHASE=rollback  restore previous binaries, config, and etcd snapshot (upgrade-rollback.sh)
# Replaced files are kept under /var/backups/rlark-kube-upgrade.
set -eu
. /var/lib/rlark/bootstrap/lib.sh
. "$B/lib-tunnel.sh"
. "$B/lib-runtime.sh"
. "$B/lib-kubelet.sh"
. "$B/lib-etcd.sh"
for part in certs control kubelet rollback; do . "$B/upgrade-$part.sh"; done
admin() { kubectl --kubeconfig /etc/kubernetes/admin.conf -n kube-system "$@"; }
as_node() { kubectl --kubeconfig /etc/kubernetes/kubelet.conf "$@"; }
# What the watchdog of the kubelet phase and the certificates phase work with on the node.
WATCH=/var/lib/rlark/kube-upgrade

# find_node: what every phase works on: the directory of the node's kubelet (BIN), its
# runtime (SOCKET), its version ($from), where what an upgrade replaces is kept ($keep)
# and its name ($node), which upgrade-cluster.sh gives.
find_node() {
  BIN=$(dirname "$(kubelet_binary)")
  [ -x "$BIN/kubelet" ] || fail "cannot find the kubelet binary of kubelet.service"
  SOCKET=$(kubelet_socket)
  [ -x "$(ctr_of "$SOCKET")" ] || fail "cannot find ctr beside the containerd of $SOCKET"
  from=$("$BIN/kubelet" --version | awk '{print $2}')
  keep=/var/backups/rlark-kube-upgrade/$from
  node=${NODE_NAME:-$(node_name)}
  # kubectl and kubeadm are the node's own where it has them; a node joined by
  # the installer has the kubelet alone, and uses the bundle's.
  export PATH="$BIN:$PATH:$B/bin"
}

# swap_would_stop_a_kubelet: swap is on, and this node's kubelet is not configured
# for it. A kubelet checks for swap only when it starts: on a node where swap was
# turned on under a running one, no kubelet starts again, the old one included.
swap_would_stop_a_kubelet() {
  [ "$(wc -l < /proc/swaps)" -gt 1 ] &&
    ! grep -rqs -E '^failSwapOn: *false' /var/lib/kubelet/config.yaml /etc/kubernetes/kubelet.conf.d &&
    ! grep -qs -e '--fail-swap-on=false' /var/lib/kubelet/kubeadm-flags.env /etc/default/kubelet /etc/sysconfig/kubelet
}
# prepare_node: before every phase but the rollback. Nothing is changed on a node whose
# kubelet would not start again.
prepare_node() {
  install -d "$keep"
  ! swap_would_stop_a_kubelet ||
    fail "swap is on ($(sed -n 2p /proc/swaps | cut -d' ' -f1)) and this node's kubelet is not configured for it (failSwapOn: false): a restarted kubelet would exit at once. Turn the swap off or declare failSwapOn: false for the node, then upgrade it"
}

phase_images() {
  # The control plane's images on every node: CoreDNS, which the control
  # plane's upgrade replaces, may be placed on any of them, and a node may
  # reach no registry that has it (a robot).
  import_images "$B/images"
  import_images "$B/images/control-plane"
  stamp "images of $KUBE_VERSION imported and pinned"
}

phase_runtime() {
  bundled=$("$B/bin/containerd" --version | awk '{print $3}' | sed 's/^v//')
  running=$("/proc/$(socket_pid "$SOCKET")/exe" --version | awk '{print $3}' | sed 's/^v//')
  # A runtime as new as the bundle's or newer is not replaced by it.
  if [ "$bundled" = "$running" ] || [ "$(printf '%s\n%s\n' "$bundled" "$running" | sort -V | tail -1)" != "$bundled" ]; then
    stamp "the kubelet runs on containerd $running ($SOCKET), not older than the bundle's $bundled: kept"
    return 0
  fi
  # A machine's own containerd stays: it may hold what the machine needs of
  # it (the NVIDIA runtime of a GPU node), and the kubelet runs on it.
  if [ "$SOCKET" != $OWN_SOCKET ]; then
    stamp "the kubelet runs on the machine's containerd $running ($SOCKET): kept"
    return 0
  fi
  install -d /opt/rlark/bin
  for binary in containerd containerd-shim-runc-v2 ctr runc; do
    replace_binary "$B/bin/$binary" "/opt/rlark/bin/$binary"
  done
  # KillMode=process: the shims, and with them the containers, go on.
  systemctl restart containerd-fleet
  retry 60 2 "containerd-fleet does not answer 2 min after its restart: journalctl -u containerd-fleet" /opt/rlark/bin/ctr -a $OWN_SOCKET version
  stamp "containerd-fleet $running -> $bundled; its containers went on running"
}

phase_confirm() {
  [ "$from" = "$KUBE_VERSION" ] || fail "the node runs $from, not $KUBE_VERSION: $(cat "$WATCH/restored" 2>/dev/null)"
  disarm
  stamp "watchdog removed: the node stays on $KUBE_VERSION"
  renew_tunnel_service
  # The kubelet's settings of this bundle, on a node the installer made.
  if [ -e /etc/kubernetes/kubelet.conf.d/10-rlark.conf ]; then
    kubelet_changed=
    kubelet_settings
    [ -z "$kubelet_changed" ] || systemctl restart kubelet
    stamp "the kubelet has this bundle's settings"
  fi
  # The node's install annotations follow it (lib.sh, node_install): the
  # bundle is this one now, the site settings are the ones the node was
  # installed from. A node the installer did not make declares nothing.
  [ ! -e /etc/rlark/node-install ] || as_node annotate node "$node" --overwrite \
    "rlark.io/node-install-spec=$(cat "$B/tag").$(cat /etc/rlark/node-install)" rlark.io/node-install-state=ok >/dev/null
}

# renew_tunnel_service: a node whose tunnel is a host service gets the bundle's
# station-gateway and its unit. The program is station-agent-host's to keep after that,
# at its image's version; the unit is nobody else's. The interface stays up across the restart.
renew_tunnel_service() {
  systemctl is-enabled rlark-station-gateway >/dev/null 2>&1 || return 0
  ! cmp -s "$B/bin/station-gateway" /opt/rlark/bin/station-gateway || return 0
  TUNNEL_INTERFACE=$(sed -n 's/.*addr show dev \([^ ]*\) .*/\1/p' /etc/systemd/system/rlark-station-gateway.service)
  install -m 755 "$B/bin/station-gateway" /opt/rlark/bin/station-gateway
  changed=
  tunnel_service
  [ "$changed" = tunnel ] || systemctl restart rlark-station-gateway
  stamp "the tunnel service runs the station-gateway of this bundle"
}

find_node
[ "$PHASE" = rollback ] || prepare_node
case $PHASE in
certs) phase_certs ;;
images) phase_images ;;
control) phase_control ;;
runtime) phase_runtime ;;
kubelet) phase_kubelet ;;
confirm) phase_confirm ;;
rollback) phase_rollback ;;
*) fail "PHASE must be certs, images, control, runtime, kubelet, confirm or rollback" ;;
esac

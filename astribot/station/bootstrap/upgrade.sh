#!/bin/sh
# Upgrades this node's Kubernetes by one minor version; station-bootstrap runs
# it as a host process from a Job that upgrade-cluster.sh pins to the node.
#   PHASE=images    import and pin this version's images (phase_images)
#   PHASE=control   run kubeadm upgrade apply/node (upgrade-control.sh)
#   PHASE=runtime   bring containerd-fleet to the bundle's version (upgrade-runtime.sh)
#   PHASE=kubelet   replace kubelet/kubectl behind a rollback watchdog (upgrade-kubelet.sh)
#   PHASE=confirm   disarm watchdog and apply bundle settings/annotations (upgrade-confirm.sh)
#   PHASE=rollback  restore previous binaries, config, and etcd snapshot (upgrade-rollback.sh)
# Replaced files are kept under /var/backups/rlark-kube-upgrade.
set -eu
. /var/lib/rlark/bootstrap/lib.sh
. "$B/lib-tunnel.sh"
. "$B/lib-runtime.sh"
. "$B/lib-kubelet.sh"
. "$B/lib-etcd.sh"
for part in control runtime kubelet confirm rollback; do . "$B/upgrade-$part.sh"; done
# What the watchdog of the kubelet phase works with on the node.
WATCH=/var/lib/rlark/kube-upgrade

# find_node: what every phase works on: the directory of the node's kubelet (BIN), its
# runtime (SOCKET), its version ($from), where what an upgrade replaces is kept ($keep)
# and its name ($node), which upgrade-cluster.sh gives.
find_node() {
  BIN=$(dirname "$(kubelet_binary)")
  [ -x "$BIN/kubelet" ] || fail "cannot find the kubelet binary of kubelet.service"
  SOCKET=$(kubelet_socket)
  [ -x "$(ctr_of "$SOCKET")" ] || fail "cannot find ctr beside the containerd of $SOCKET"
  from=$(kubelet_version "$BIN/kubelet")
  keep=/var/backups/rlark-kube-upgrade/$from
  node=${NODE_NAME:-$(node_name)}
  # kubectl and kubeadm are the node's own where it has them; a node joined by
  # the installer has the kubelet alone, and uses the bundle's.
  export PATH="$BIN:$PATH:$B/bin"
}

# kubelet_takes_swap: this node's kubelet is configured to start where swap is on.
kubelet_takes_swap() {
  grep -rqs '^failSwapOn: *false' /var/lib/kubelet/config.yaml $KUBELET_CONF_D || [ "$(kubelet_flag fail-swap-on)" = false ]
}
# refuse_swap: a kubelet checks for swap only when it starts: where swap was turned on under a running one, no kubelet
# starts again, the old one included. Asked with the images, before the cluster's control plane is upgraded, and again
# before the kubelet is replaced: swap may be turned on in between. Not asked to confirm: a refusal there would leave
# the watchdog to restart a kubelet that runs.
refuse_swap() {
  if [ "$(wc -l < /proc/swaps)" -gt 1 ] && ! kubelet_takes_swap; then
    fail "swap is on ($(sed -n 2p /proc/swaps | cut -d' ' -f1)) and this node's kubelet is not configured for it" \
      "(failSwapOn: false): a restarted kubelet would exit at once. Turn the swap off or declare failSwapOn: false for" \
      "the node, then upgrade it"
  fi
}

phase_images() {
  refuse_swap
  # The control plane's images on every node: CoreDNS, which the control
  # plane's upgrade replaces, may be placed on any of them, and a node may
  # reach no registry that has it (a robot).
  import_images "$SOCKET" "$B/images"
  import_images "$SOCKET" "$B/images/control-plane"
  stamp "images of $KUBE_VERSION imported and pinned"
}

find_node
[ "$PHASE" = rollback ] || install -d "$keep"
case $PHASE in
images) phase_images ;;
control) phase_control ;;
runtime) phase_runtime ;;
kubelet) phase_kubelet ;;
confirm) phase_confirm ;;
rollback) phase_rollback ;;
*) fail "PHASE must be images, control, runtime, kubelet, confirm or rollback" ;;
esac

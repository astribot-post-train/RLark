#!/bin/sh
# Upgrades this node's Kubernetes by one minor version; station-bootstrap runs
# it as a host process from a Job that upgrade-cluster.sh pins to the node.
#   PHASE=certs     reissue control-plane certs lacking a node address (upgrade-certs.sh: phase_certs)
#   PHASE=images    import and pin this version's images (phase_images)
#   PHASE=control   run kubeadm upgrade apply/node (phase_control)
#   PHASE=runtime   bring containerd-fleet to the bundle's version (phase_runtime)
#   PHASE=kubelet   replace kubelet/kubectl behind a rollback watchdog (phase_kubelet)
#   PHASE=confirm   disarm watchdog and apply bundle settings/annotations (phase_confirm)
#   PHASE=rollback  restore previous binaries, config, and etcd snapshot (phase_rollback)
# Replaced files are kept under /var/backups/rlark-kube-upgrade.
set -eu
. /var/lib/rlark/bootstrap/lib.sh
. "$B/lib-tunnel.sh"
. "$B/lib-runtime.sh"
. "$B/lib-kubelet.sh"
admin() { kubectl --kubeconfig /etc/kubernetes/admin.conf -n kube-system "$@"; }
as_node() { kubectl --kubeconfig /etc/kubernetes/kubelet.conf "$@"; }
WATCHDOG=rlark-kube-upgrade-watchdog
WATCH=/var/lib/rlark/kube-upgrade
disarm() {
  systemctl disable --now $WATCHDOG.timer >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/$WATCHDOG.timer /etc/systemd/system/$WATCHDOG.service "$WATCH/restore.sh"
  systemctl daemon-reload
}

# find_node: what every phase works on: the directory of the node's kubelet (BIN), its
# runtime (SOCKET), its version ($from), where what an upgrade replaces is kept ($keep)
# and its name ($node), which upgrade-cluster.sh gives.
find_node() {
  BIN=$(dirname "$(systemctl show kubelet -p ExecStart --value | sed -n 's/.*path=\([^ ;]*kubelet\) .*/\1/p')")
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

phase_control() {
  phase_images
  keep_before_upgrade
  options=
  # kubeadm writes the kubelet's configuration anew from the cluster's.
  if [ -s "$keep/kubelet-overrides.yaml" ]; then
    install -d "$keep/patches"
    cp "$keep/kubelet-overrides.yaml" "$keep/patches/kubeletconfiguration+merge.yaml"
    options="--patches $keep/patches"
    stamp "kept from this node's kubelet configuration: $(grep -v -E '^(apiVersion|kind):' "$keep/kubelet-overrides.yaml" | grep -E '^[a-zA-Z]' | cut -d: -f1 | tr '\n' ' ')"
  fi
  install -m 755 "$B/bin/kubeadm" "$BIN/kubeadm"
  preflight=$(cgroup_v1)
  [ -z "$preflight" ] || options="$options --ignore-preflight-errors=$preflight"
  if [ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ]; then
    upgrade_node_configuration $options
  elif [ "$(control_plane_versions)" = "$KUBE_VERSION" ]; then
    rewrite_controller_manager
  else
    logged "$keep/upgrade-apply.log" "kubeadm upgrade apply" \
      kubeadm upgrade apply "$KUBE_VERSION" --yes $options
    stamp "control plane at $KUBE_VERSION"
  fi
}

# control_plane_versions: the versions this node's control-plane components run, one a line.
control_plane_versions() {
  sed -n 's/^ *image: .*\/kube-\(apiserver\|controller-manager\|scheduler\):\(.*\)$/\2/p' /etc/kubernetes/manifests/kube-*.yaml | sort -u
}
# keep_before_upgrade: what the rollback puts back, and what this node's kubelet
# configuration has that the cluster's does not, each kept by the first run only
# of an upgrade, which marks them. Unmarked ones are older than it: of a run at the
# cluster's own version, or of an upgrade that was rolled back.
keep_before_upgrade() {
  [ -e "$keep/upgrading" ] || (cd "$keep" && rm -rf kubeadm etc-kubernetes kubelet etcd-snapshot.db kubelet-overrides.yaml bin)
  [ "$from" = "$KUBE_VERSION" ] || touch "$keep/upgrading"
  [ -e "$keep/kubeadm" ] || cp -a "$BIN/kubeadm" "$keep/kubeadm"
  [ -d "$keep/etc-kubernetes" ] || cp -a /etc/kubernetes "$keep/etc-kubernetes"
  if [ ! -d "$keep/kubelet" ]; then
    install -d "$keep/kubelet"
    cp -a /var/lib/kubelet/config.yaml /var/lib/kubelet/kubeadm-flags.env "$keep/kubelet/"
  fi
  keep_etcd_snapshot
  if [ ! -e "$keep/kubelet-overrides.yaml" ]; then
    as_node -n kube-system get configmap kubelet-config -o jsonpath='{.data.kubelet}' > "$keep/cluster-kubelet.yaml"
    "$B/station-bootstrap" kubelet-overrides /var/lib/kubelet/config.yaml "$keep/cluster-kubelet.yaml" > "$keep/kubelet-overrides.yaml"
  fi
}
# keep_etcd_snapshot: the one upgrade-cluster.sh took just before it started this
# phase. A run that goes on after a failed one finds the control plane at
# KUBE_VERSION already: its snapshot is not of the state before the upgrade, and
# the one that is stays.
keep_etcd_snapshot() {
  snapshot=/var/lib/etcd/rlark-snapshot-before-$KUBE_VERSION.db
  [ -e "$snapshot" ] || return 0
  if grep -q "kube-apiserver:$KUBE_VERSION\$" /etc/kubernetes/manifests/kube-apiserver.yaml; then
    rm -f "$snapshot"
  else
    mv "$snapshot" "$keep/etcd-snapshot.db"
  fi
}

# rewrite_controller_manager: at the version it runs, the control plane is not
# upgraded again: that renews every certificate and starts etcd and the API server
# anew (the API is away for a minute and more). What the cluster's configuration
# says of the controller manager is written into its manifest alone, and the
# kubelet starts it anew if that changed it.
rewrite_controller_manager() {
  {
    printf 'apiVersion: kubeadm.k8s.io/v1beta4\nkind: InitConfiguration\n---\n'
    admin get configmap kubeadm-config -o jsonpath='{.data.ClusterConfiguration}'
  } > "$keep/kubeadm.yaml"
  logged "$keep/controller-manager.log" "kubeadm init phase control-plane controller-manager" \
    kubeadm init phase control-plane controller-manager --config "$keep/kubeadm.yaml"
  stamp "control plane at $KUBE_VERSION already: the controller manager's manifest written from the cluster's configuration"
}

# upgrade_node_configuration OPTION...: kubeadm upgrade node with the options.
upgrade_node_configuration() {
  # kubeadm reads the node's runtime socket from an annotation of the Node,
  # which a node that was not joined by kubeadm join alone may lack.
  [ -n "$(as_node get node "$node" -o jsonpath='{.metadata.annotations.kubeadm\.alpha\.kubernetes\.io/cri-socket}')" ] ||
    as_node annotate node "$node" "kubeadm.alpha.kubernetes.io/cri-socket=unix://$SOCKET" >/dev/null
  logged "$keep/upgrade-node.log" "kubeadm upgrade node" \
    kubeadm upgrade node "$@"
  stamp "node configuration at $KUBE_VERSION"
}

phase_runtime() {
  bundled=$("$B/bin/containerd" --version | awk '{print $3}' | sed 's/^v//')
  fleet=/run/containerd-fleet/containerd.sock
  running=$("/proc/$(socket_pid "$SOCKET")/exe" --version | awk '{print $3}' | sed 's/^v//')
  # A runtime as new as the bundle's or newer is not replaced by it.
  if [ "$bundled" = "$running" ] || [ "$(printf '%s\n%s\n' "$bundled" "$running" | sort -V | tail -1)" != "$bundled" ]; then
    stamp "the kubelet runs on containerd $running ($SOCKET), not older than the bundle's $bundled: kept"
    return 0
  fi
  # A machine's own containerd stays: it may hold what the machine needs of
  # it (the NVIDIA runtime of a GPU node), and the kubelet runs on it.
  if [ "$SOCKET" != $fleet ]; then
    stamp "the kubelet runs on the machine's containerd $running ($SOCKET): kept"
    return 0
  fi
  install -d /opt/rlark/bin
  for binary in containerd containerd-shim-runc-v2 ctr runc; do
    replace_binary "$B/bin/$binary" "/opt/rlark/bin/$binary"
  done
  # KillMode=process: the shims, and with them the containers, go on.
  systemctl restart containerd-fleet
  retry 60 2 "containerd-fleet does not answer 2 min after its restart: journalctl -u containerd-fleet" /opt/rlark/bin/ctr -a $fleet version
  stamp "containerd-fleet $running -> $bundled; its containers went on running"
}

phase_kubelet() {
  [ "$from" != "$KUBE_VERSION" ] || { stamp "the kubelet is already $KUBE_VERSION"; return 0; }
  # kubectl is replaced where the node has one; none is given to a node without.
  if [ ! -e "$keep/bin/kubelet" ]; then
    install -d "$keep/bin"
    cp -a "$BIN/kubelet" "$keep/bin/"
    [ ! -e "$BIN/kubectl" ] || cp -a "$BIN/kubectl" "$keep/bin/"
  fi
  replace_binary "$B/bin/kubelet" "$BIN/kubelet"
  preflight=$(cgroup_v1)
  [ -z "$preflight" ] || stamp "this node runs cgroup v1: the kubelet of $KUBE_VERSION is told to start on it ($CGROUP_V1_CONF)"
  [ ! -e "$keep/bin/kubectl" ] || replace_binary "$B/bin/kubectl" "$BIN/kubectl"
  arm_watchdog
  systemctl restart kubelet
  if ! wait_for 60 2 kubelet_healthy; then
    # No reason to wait for the timer: the same way back, now.
    systemctl start $WATCHDOG.service || true
    [ ! -e /etc/rlark/node-install ] || as_node annotate node "$node" --overwrite \
      "rlark.io/node-install-state=the kubelet of $KUBE_VERSION did not start; back on $from" >/dev/null 2>&1 || true
    grep -v -E 'Failed to ensure lease|Unable to register node|node .* not found' "$keep/kubelet-failed.log" | tail -15 >&2
    fail "the kubelet of $KUBE_VERSION was not healthy 2 min after its start; its log is $keep/kubelet-failed.log. $(cat "$WATCH/restored")"
  fi
  stamp "kubelet $("$BIN/kubelet" --version | awk '{print $2}') healthy"
}

# arm_watchdog: the way back needs neither the kubelet, nor the API, nor this
# process. It survives a reboot (the timer then counts anew).
arm_watchdog() {
  install -d "$WATCH"
  rm -f "$WATCH/restored"
  cat > "$WATCH/restore.sh" <<RESTORE
#!/bin/sh
# Written by upgrade.sh before the kubelet of $KUBE_VERSION was started: back to $from.
. $B/lib.sh
journalctl -u kubelet --no-pager --since "-5min" > "$keep/kubelet-failed.log" 2>&1
restore_kubelet_binaries "$keep" "$BIN"
cp -a "$keep/kubelet/config.yaml" "$keep/kubelet/kubeadm-flags.env" /var/lib/kubelet/
systemctl disable --now $WATCHDOG.timer
systemctl restart kubelet
# Once, and the outcome is left here: nothing tries again.
state="NOT healthy 2 min after its start either (journalctl -u kubelet): the node needs a person"
! wait_for 60 2 kubelet_healthy || state=healthy
date "+%F %T the kubelet of $KUBE_VERSION was not confirmed; back on $from, whose kubelet is \$state" > "$WATCH/restored"
[ "\$state" = healthy ]
RESTORE
  cat > /etc/systemd/system/$WATCHDOG.service <<UNIT
[Unit]
Description=Back to the kubelet of $from unless the upgrade to $KUBE_VERSION is confirmed
[Service]
Type=oneshot
ExecStart=/bin/sh $WATCH/restore.sh
UNIT
  cat > /etc/systemd/system/$WATCHDOG.timer <<UNIT
[Timer]
OnActiveSec=${WATCHDOG_SECONDS:-600}
AccuracySec=1
[Install]
WantedBy=timers.target
UNIT
  systemctl daemon-reload
  systemctl enable $WATCHDOG.timer >/dev/null 2>&1
  systemctl restart $WATCHDOG.timer
  stamp "watchdog set: back on $from in ${WATCHDOG_SECONDS:-600} s unless confirmed"
}

phase_confirm() {
  [ "$from" = "$KUBE_VERSION" ] || fail "the node runs $from, not $KUBE_VERSION: $(cat "$WATCH/restored" 2>/dev/null)"
  disarm
  stamp "watchdog removed: the node stays on $KUBE_VERSION"
  renew_tunnel_service
  # The kubelet's settings of this bundle, on a node the installer made.
  if [ -e /etc/kubernetes/kubelet.conf.d/10-rlark.conf ]; then
    changed=
    kubelet_settings
    [ -z "$changed" ] || systemctl restart kubelet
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

phase_rollback() {
  disarm
  keep=/var/backups/rlark-kube-upgrade/$KUBE_VERSION
  [ -d "$keep/etc-kubernetes" ] || { stamp "nothing of $KUBE_VERSION is kept under $keep: this node was not upgraded from it"; return 0; }
  if [ -e "$keep/etc-kubernetes/manifests/kube-apiserver.yaml" ]; then
    roll_back_control_plane
  else
    systemctl stop kubelet
  fi
  cp -a "$keep/kubelet/config.yaml" "$keep/kubelet/kubeadm-flags.env" /var/lib/kubelet/
  [ ! -e "$keep/bin/kubelet" ] || restore_kubelet_binaries "$keep" "$BIN"
  systemctl start kubelet
  retry 90 2 "the kubelet is not healthy 3 min after the rollback: journalctl -u kubelet" kubelet_healthy
  rm -f "$keep/upgrading"
  stamp "node back at $("$BIN/kubelet" --version | awk '{print $2}')"
}

# roll_back_control_plane: etcd's snapshot and /etc/kubernetes of before the
# upgrade, with the kubelet stopped; what they replace is kept in $aside. The other
# nodes are taken back through their kubelets.
roll_back_control_plane() {
  [ -e "$keep/etcd-snapshot.db" ] || fail "no etcd snapshot of $KUBE_VERSION in $keep"
  aside=/var/backups/rlark-kube-upgrade/failed-$from-$(date +%Y%m%d%H%M%S)
  install -d "$aside"
  # The kubelet stops the control plane when its manifests go.
  mv /etc/kubernetes/manifests "$aside/manifests"
  install -d /etc/kubernetes/manifests
  retry 60 2 "etcd is still running 2 min after its manifest was removed" ports_closed 2379 2380
  systemctl stop kubelet
  [ ! -d /var/lib/etcd ] || mv /var/lib/etcd "$aside/etcd"
  manifest=$keep/etc-kubernetes/manifests/etcd.yaml
  flag() { sed -n "s/^ *- --$1=//p" "$manifest"; }
  logged "$aside/etcd-restore.log" "etcd restore; the data directory of $from is $aside/etcd" \
    etcd_restore "$(sed -n 's/^ *image: //p' "$manifest")" "$keep/etcd-snapshot.db" \
    "$(flag name)" "$(flag initial-cluster)" "$(flag initial-advertise-peer-urls)"
  stamp "etcd holds the snapshot taken before the upgrade from $KUBE_VERSION"
  cp -a /etc/kubernetes "$aside/etc-kubernetes"
  rm -rf /etc/kubernetes
  cp -a "$keep/etc-kubernetes" /etc/kubernetes
  install -m 755 "$keep/kubeadm" "$BIN/kubeadm"
}

find_node
[ "$PHASE" = rollback ] || prepare_node
case $PHASE in
certs) . "$B/upgrade-certs.sh"; phase_certs ;;
images) phase_images ;;
control) phase_control ;;
runtime) phase_runtime ;;
kubelet) phase_kubelet ;;
confirm) phase_confirm ;;
rollback) phase_rollback ;;
*) fail "PHASE must be certs, images, control, runtime, kubelet, confirm or rollback" ;;
esac

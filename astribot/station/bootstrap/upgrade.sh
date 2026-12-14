#!/bin/sh
# Upgrades this node's Kubernetes by one minor version; station-bootstrap runs
# it as a host process from a Job that upgrade-cluster.sh pins to the node.
#   PHASE=certs     reissue control-plane certs lacking a node address (upgrade-certs.sh: phase_certs)
#   PHASE=images    import and pin this version's images (phase_images)
#   PHASE=control   run kubeadm upgrade apply/node (phase_control)
#   PHASE=runtime   update or switch the kubelet to containerd-fleet (phase_runtime, upgrade-runtime.sh)
#   PHASE=kubelet   replace kubelet/kubectl behind a rollback watchdog (phase_kubelet)
#   PHASE=confirm   disarm watchdog and apply bundle settings/annotations (phase_confirm)
#   PHASE=rollback  restore previous binaries, config, and etcd snapshot (phase_rollback)
# Replaced files are kept under /var/backups/rlark-kube-upgrade.
set -eu
. /var/lib/rlark/bootstrap/lib.sh
BIN=$(dirname "$(systemctl show kubelet -p ExecStart --value | sed -n 's/.*path=\([^ ;]*kubelet\) .*/\1/p')")
[ -x "$BIN/kubelet" ] || fail "cannot find the kubelet binary of kubelet.service"
SOCKET=$(kubelet_socket)
CTR=$(ctr_of "$SOCKET")
[ -x "$CTR" ] || fail "cannot find ctr beside the containerd of $SOCKET"
from=$("$BIN/kubelet" --version | awk '{print $2}')
keep=/var/backups/rlark-kube-upgrade/$from
[ "$PHASE" = rollback ] || install -d "$keep"
# kubectl and kubeadm are the node's own where it has them; a node joined by
# the installer has the kubelet alone, and uses the bundle's.
export PATH="$BIN:$PATH:$B/bin"
admin() { kubectl --kubeconfig /etc/kubernetes/admin.conf -n kube-system "$@"; }
as_node() { kubectl --kubeconfig /etc/kubernetes/kubelet.conf "$@"; }
WATCHDOG=rlark-kube-upgrade-watchdog
WATCH=/var/lib/rlark/kube-upgrade
disarm() {
  systemctl disable --now $WATCHDOG.timer >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/$WATCHDOG.timer /etc/systemd/system/$WATCHDOG.service "$WATCH/restore.sh"
  systemctl daemon-reload
}
# A kubelet checks for swap only when it starts. On a node where swap was
# turned on under a running kubelet that is not configured for it, no kubelet
# starts again, the old one included: nothing is changed on such a node.
if [ "$PHASE" != rollback ] && [ "$(wc -l < /proc/swaps)" -gt 1 ] &&
  ! grep -rqs -E '^failSwapOn: *false' /var/lib/kubelet/config.yaml /etc/kubernetes/kubelet.conf.d &&
  ! grep -qs -e '--fail-swap-on=false' /var/lib/kubelet/kubeadm-flags.env /etc/default/kubelet /etc/sysconfig/kubelet; then
  fail "swap is on ($(sed -n 2p /proc/swaps | cut -d' ' -f1)) and this node's kubelet is not configured for it (failSwapOn: false): a restarted kubelet would exit at once. Turn the swap off or declare failSwapOn: false for the node, then upgrade it"
fi

# The node's name: upgrade-cluster.sh names it; run by hand, lib.sh's node_name.
node=${NODE_NAME:-$(node_name)}

phase_images() {
  # The control plane's images on every node: CoreDNS, which the control
  # plane's upgrade replaces, may be placed on any of them, and a node may
  # reach no registry that has it (a robot).
  import_images "$B/images"
  [ ! -d "$B/images/control-plane" ] || import_images "$B/images/control-plane"
  stamp "images of $KUBE_VERSION imported and pinned"
}

phase_control() {
  phase_images
  [ -e "$keep/kubeadm" ] || cp -a "$BIN/kubeadm" "$keep/kubeadm"
  [ -d "$keep/etc-kubernetes" ] || cp -a /etc/kubernetes "$keep/etc-kubernetes"
  [ -d "$keep/kubelet" ] || { install -d "$keep/kubelet" && cp -a /var/lib/kubelet/config.yaml /var/lib/kubelet/kubeadm-flags.env "$keep/kubelet/"; }
  # upgrade-cluster.sh took this snapshot just before it started this phase.
  # A run that goes on after a failed one finds the control plane at
  # KUBE_VERSION already: its snapshot is not of the state before the upgrade,
  # and the one that is stays.
  snapshot=/var/lib/etcd/rlark-snapshot-before-$KUBE_VERSION.db
  if [ -e "$snapshot" ]; then
    if grep -q "kube-apiserver:$KUBE_VERSION\$" /etc/kubernetes/manifests/kube-apiserver.yaml; then rm -f "$snapshot"; else mv "$snapshot" "$keep/etcd-snapshot.db"; fi
  fi
  # What this node's kubelet configuration has that the cluster's does not is
  # carried across: kubeadm writes the file anew from the cluster's.
  patches=
  if [ ! -e "$keep/kubelet-overrides.yaml" ]; then
    as_node -n kube-system get configmap kubelet-config -o jsonpath='{.data.kubelet}' > "$keep/cluster-kubelet.yaml"
    "$B/station-bootstrap" kubelet-overrides /var/lib/kubelet/config.yaml "$keep/cluster-kubelet.yaml" > "$keep/kubelet-overrides.yaml"
  fi
  if [ -s "$keep/kubelet-overrides.yaml" ]; then
    install -d "$keep/patches"
    cp "$keep/kubelet-overrides.yaml" "$keep/patches/kubeletconfiguration+merge.yaml"
    patches="--patches $keep/patches"
    stamp "kept from this node's kubelet configuration: $(grep -v -E '^(apiVersion|kind):' "$keep/kubelet-overrides.yaml" | grep -E '^[a-zA-Z]' | cut -d: -f1 | tr '\n' ' ')"
  fi
  install -m 755 "$B/bin/kubeadm" "$BIN/kubeadm"
  preflight=$(cgroup_v1 "$KUBE_VERSION")
  if [ -e /etc/kubernetes/manifests/kube-apiserver.yaml ]; then
    # What a control plane made by this bundle is given (control-plane.sh),
    # one made before gets here: kubeadm writes the manifests from it. The robot
    # and cloud GPU clusters have it; the office dev cluster is not verified.
    admin get configmap kubeadm-config -o jsonpath='{.data.ClusterConfiguration}' > "$keep/ClusterConfiguration.before.yaml"
    if ! grep -q terminated-pod-gc-threshold "$keep/ClusterConfiguration.before.yaml"; then
      "$B/station-bootstrap" controller-manager-arg "$keep/ClusterConfiguration.before.yaml" terminated-pod-gc-threshold 100 > "$keep/ClusterConfiguration"
      admin create configmap kubeadm-config --from-file="ClusterConfiguration=$keep/ClusterConfiguration" --dry-run=client -o yaml | admin replace -f - >/dev/null
    fi
    if [ "$(sed -n 's/^ *image: .*\/kube-\(apiserver\|controller-manager\|scheduler\):\(.*\)$/\2/p' /etc/kubernetes/manifests/kube-*.yaml | sort -u)" = "$KUBE_VERSION" ]; then
      # At the version it runs, the control plane is not upgraded again: that
      # renews every certificate and starts etcd and the API server anew (the
      # API is away for a minute and more). What the cluster's configuration
      # says of the controller manager is written into its manifest alone, and
      # the kubelet starts it anew if that changed it.
      { printf 'apiVersion: kubeadm.k8s.io/v1beta4\nkind: InitConfiguration\n---\n'; admin get configmap kubeadm-config -o jsonpath='{.data.ClusterConfiguration}'; } > "$keep/kubeadm.yaml"
      kubeadm init phase control-plane controller-manager --config "$keep/kubeadm.yaml" > "$keep/controller-manager.log" 2>&1 || { tail -15 "$keep/controller-manager.log" >&2; fail "kubeadm init phase control-plane controller-manager"; }
      stamp "control plane at $KUBE_VERSION already: the controller manager's manifest written from the cluster's configuration"
    else
      kubeadm upgrade apply "$KUBE_VERSION" --yes $patches ${preflight:+--ignore-preflight-errors=$preflight} > "$keep/upgrade-apply.log" 2>&1 || { tail -25 "$keep/upgrade-apply.log" >&2; fail "kubeadm upgrade apply"; }
      stamp "control plane at $KUBE_VERSION"
    fi
  else
    # kubeadm reads the node's runtime socket from an annotation of the Node,
    # which a node that was not joined by kubeadm join alone may lack: the
    # nodes of the robot and cloud GPU clusters all lack it.
    [ -n "$(as_node get node "$node" -o jsonpath='{.metadata.annotations.kubeadm\.alpha\.kubernetes\.io/cri-socket}')" ] ||
      as_node annotate node "$node" "kubeadm.alpha.kubernetes.io/cri-socket=unix://$SOCKET" >/dev/null
    kubeadm upgrade node $patches ${preflight:+--ignore-preflight-errors=$preflight} > "$keep/upgrade-node.log" 2>&1 || { tail -25 "$keep/upgrade-node.log" >&2; fail "kubeadm upgrade node"; }
    stamp "node configuration at $KUBE_VERSION"
  fi
}

phase_runtime() {
  bundled=$("$B/bin/containerd" --version | awk '{print $3}' | sed 's/^v//')
  fleet=/run/containerd-fleet/containerd.sock
  pid=$(socket_pid "$SOCKET")
  running=$("/proc/$pid/exe" --version | awk '{print $3}' | sed 's/^v//')
  # A runtime as new as the bundle's or newer is not replaced by it.
  if [ "$bundled" = "$running" ] || [ "$(printf '%s\n%s\n' "$bundled" "$running" | sort -V | tail -1)" != "$bundled" ]; then
    stamp "the kubelet runs on containerd $running ($SOCKET), not older than the bundle's $bundled: kept"; exit 0
  fi
  # A machine's own containerd 2 stays: it may hold what the machine needs of
  # it (the NVIDIA runtime of a GPU node), and the kubelet runs on it.
  if [ "$SOCKET" != $fleet ] && [ "${running%%.*}" -ge 2 ]; then
    stamp "the kubelet runs on the machine's containerd $running ($SOCKET): kept"; exit 0
  fi
  install -d /opt/rlark/bin
  for binary in containerd containerd-shim-runc-v2 ctr runc; do
    replace_binary "$B/bin/$binary" "/opt/rlark/bin/$binary"
  done
  if [ "$SOCKET" = $fleet ]; then
    # KillMode=process: the shims, and with them the containers, go on.
    systemctl restart containerd-fleet
    retry 60 2 "containerd-fleet does not answer 2 min after its restart: journalctl -u containerd-fleet" /opt/rlark/bin/ctr -a $fleet version
    stamp "containerd-fleet $running -> $bundled; its containers went on running"; exit 0
  fi
  . "$B/upgrade-runtime.sh"
  runtime_beside
  runtime_switch
}

phase_kubelet() {
  [ "$from" != "$KUBE_VERSION" ] || { stamp "the kubelet is already $KUBE_VERSION"; exit 0; }
  # kubectl is replaced where the node has one; none is given to a node without.
  [ -e "$keep/bin/kubelet" ] || { install -d "$keep/bin" && cp -a "$BIN/kubelet" "$keep/bin/" && { [ ! -e "$BIN/kubectl" ] || cp -a "$BIN/kubectl" "$keep/bin/"; }; }
  replace_binary "$B/bin/kubelet" "$BIN/kubelet"
  preflight=$(cgroup_v1 "$KUBE_VERSION")
  [ -z "$preflight" ] || stamp "this node runs cgroup v1: the kubelet of $KUBE_VERSION is told to start on it ($CGROUP_V1_CONF)"
  minor=$(echo "$KUBE_VERSION" | sed -E 's/^v1\.([0-9]+)\..*/\1/')
  # kubelet 1.35 has no --pod-infra-container-image; kubeadm 1.35 on does not
  # take it out of the flags a node was given before 1.35 (whether a node's
  # files still hold it was not checked on the hosts).
  if [ "$minor" -ge 35 ]; then
    for file in /var/lib/kubelet/kubeadm-flags.env /etc/default/kubelet /etc/sysconfig/kubelet; do
      [ ! -e "$file" ] || sed -i 's/ *--pod-infra-container-image=[^ "]*//' "$file"
    done
  fi
  [ ! -e "$keep/bin/kubectl" ] || replace_binary "$B/bin/kubectl" "$BIN/kubectl"
  # The watchdog: the way back needs neither the kubelet, nor the API, nor
  # this process. It survives a reboot (the timer then counts anew).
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
  printf '[Unit]\nDescription=Back to the kubelet of %s unless the upgrade to %s is confirmed\n[Service]\nType=oneshot\nExecStart=/bin/sh %s/restore.sh\n' "$from" "$KUBE_VERSION" "$WATCH" > /etc/systemd/system/$WATCHDOG.service
  printf '[Timer]\nOnActiveSec=%s\nAccuracySec=1\n[Install]\nWantedBy=timers.target\n' "${WATCHDOG_SECONDS:-600}" > /etc/systemd/system/$WATCHDOG.timer
  systemctl daemon-reload
  systemctl enable $WATCHDOG.timer >/dev/null 2>&1
  systemctl restart $WATCHDOG.timer
  stamp "watchdog set: back on $from in ${WATCHDOG_SECONDS:-600} s unless confirmed"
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

phase_confirm() {
  [ "$from" = "$KUBE_VERSION" ] || fail "the node runs $from, not $KUBE_VERSION: $(cat "$WATCH/restored" 2>/dev/null)"
  disarm
  stamp "watchdog removed: the node stays on $KUBE_VERSION"
  # A node whose tunnel is a host service gets the bundle's station-gateway
  # here: no DaemonSet brings it one. The interface stays up across the restart.
  if systemctl is-enabled rlark-station-gateway >/dev/null 2>&1 && ! cmp -s "$B/bin/station-gateway" /opt/rlark/bin/station-gateway; then
    (TUNNEL_INTERFACE=$(sed -n 's/.*addr show dev \([^ ]*\) .*/\1/p' /etc/systemd/system/rlark-station-gateway.service)
     install -m 755 "$B/bin/station-gateway" /opt/rlark/bin/station-gateway
     tunnel_service
     [ "${changed:-}" = tunnel ] || systemctl restart rlark-station-gateway)
    stamp "the tunnel service runs the station-gateway of this bundle"
  fi
  # The kubelet's settings of this bundle, on a node the installer made.
  if [ -e /etc/kubernetes/kubelet.conf.d/10-rlark.conf ]; then
    (changed=; kubelet_settings; [ -z "$changed" ] || systemctl restart kubelet)
    stamp "the kubelet has this bundle's settings"
  fi
  # The node's install annotations follow it (lib.sh, node_install): the
  # bundle is this one now, the site settings are the ones the node was
  # installed from. A node the installer did not make declares nothing.
  [ ! -e /etc/rlark/node-install ] || as_node annotate node "$node" --overwrite \
    "rlark.io/node-install-spec=$(cat "$B/tag").$(cat /etc/rlark/node-install)" rlark.io/node-install-state=ok >/dev/null
}

phase_rollback() {
  disarm
  keep=/var/backups/rlark-kube-upgrade/$KUBE_VERSION
  [ -d "$keep/etc-kubernetes" ] || { stamp "nothing of $KUBE_VERSION is kept under $keep: this node was not upgraded from it"; exit 0; }
  if [ -e "$keep/etc-kubernetes/manifests/kube-apiserver.yaml" ]; then
    [ -e "$keep/etcd-snapshot.db" ] || fail "no etcd snapshot of $KUBE_VERSION in $keep"
    # The kubelet stops the control plane when its manifests go.
    aside=/var/backups/rlark-kube-upgrade/failed-$from-$(date +%Y%m%d%H%M%S)
    install -d "$aside"
    mv /etc/kubernetes/manifests "$aside/manifests" && install -d /etc/kubernetes/manifests
    retry 60 2 "etcd is still running 2 min after its manifest was removed" ports_closed 2379 2380
    systemctl stop kubelet
    [ ! -d /var/lib/etcd ] || mv /var/lib/etcd "$aside/etcd"
    manifest=$keep/etc-kubernetes/manifests/etcd.yaml
    # The revision is raised past anything a client has seen: a kubelet that
    # holds a later resource version than the snapshot's would otherwise wait
    # for it for ever, and the other nodes are taken back through their kubelets.
    flag() { sed -n "s/^ *- --$1=//p" "$manifest"; }
    "$CTR" -a "$SOCKET" -n k8s.io run --rm --mount "type=bind,src=/var/lib,dst=/var/lib,options=rbind:rw" --mount "type=bind,src=$keep,dst=/keep,options=rbind:ro" \
      "$(sed -n 's/^ *image: //p' "$manifest")" rlark-etcd-restore etcdutl snapshot restore /keep/etcd-snapshot.db --data-dir /var/lib/etcd \
      --bump-revision 1000000000 --mark-compacted \
      --name "$(flag name)" --initial-cluster "$(flag initial-cluster)" --initial-advertise-peer-urls "$(flag initial-advertise-peer-urls)" > "$aside/etcd-restore.log" 2>&1 ||
      { tail -20 "$aside/etcd-restore.log" >&2; fail "etcd restore; the data directory of $from is $aside/etcd"; }
    stamp "etcd holds the snapshot taken before the upgrade from $KUBE_VERSION"
    cp -a /etc/kubernetes "$aside/etc-kubernetes"
    rm -rf /etc/kubernetes && cp -a "$keep/etc-kubernetes" /etc/kubernetes
    install -m 755 "$keep/kubeadm" "$BIN/kubeadm"
  else
    systemctl stop kubelet
  fi
  cp -a "$keep/kubelet/config.yaml" "$keep/kubelet/kubeadm-flags.env" /var/lib/kubelet/
  [ ! -e "$keep/bin/kubelet" ] || restore_kubelet_binaries "$keep" "$BIN"
  systemctl start kubelet
  retry 90 2 "the kubelet is not healthy 3 min after the rollback: journalctl -u kubelet" kubelet_healthy
  stamp "node back at $("$BIN/kubelet" --version | awk '{print $2}')"
}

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

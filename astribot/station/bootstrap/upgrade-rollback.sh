#!/bin/sh
# upgrade.sh, PHASE=rollback: the node as it was before its upgrade from KUBE_VERSION.
# Sourced by upgrade.sh.

phase_rollback() {
  disarm
  keep=/var/backups/rlark-kube-upgrade/$KUBE_VERSION
  if [ ! -d "$keep/etc-kubernetes" ]; then
    stamp "nothing of $KUBE_VERSION is kept under $keep: this node was not upgraded from it"
    return 0
  fi
  if [ -e "$keep/etc-kubernetes/manifests/kube-apiserver.yaml" ]; then
    roll_back_control_plane
  else
    systemctl stop kubelet
  fi
  cp -a "$keep/kubelet/config.yaml" "$keep/kubelet/kubeadm-flags.env" /var/lib/kubelet/
  if [ -e "$keep/bin/kubelet" ]; then restore_kubelet_binaries "$keep" "$BIN"; fi
  systemctl start kubelet
  retry 90 2 "the kubelet is not healthy 3 min after the rollback: journalctl -u kubelet" kubelet_healthy
  rm -f "$keep/upgrading"
  stamp "node back at $(kubelet_version "$BIN/kubelet")"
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
  if [ -d /var/lib/etcd ]; then mv /var/lib/etcd "$aside/etcd"; fi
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

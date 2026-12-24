#!/bin/sh
# upgrade.sh, PHASE=rollback: the node as it was before its upgrade from KUBE_VERSION.
# Sourced by upgrade.sh.

phase_rollback() {
  disarm
  local kept="/var/backups/rlark-kube-upgrade/$KUBE_VERSION"
  if [ ! -d "$kept/etc-kubernetes" ]; then
    stamp "nothing of $KUBE_VERSION is kept under $kept: this node was not upgraded from it"
    return 0
  fi
  if [ -e "$kept/etc-kubernetes/manifests/kube-apiserver.yaml" ]; then
    roll_back_control_plane "$kept"
  else
    systemctl stop kubelet
  fi
  restore_kubelet "$kept" "$BIN"
  systemctl start kubelet
  retry 90 2 "the kubelet is not healthy 3 min after the rollback: journalctl -u kubelet" kubelet_healthy
  rm -f "$kept/upgrading"
  stamp "node back at $(kubelet_version "$BIN/kubelet")"
}

# roll_back_control_plane KEPT: etcd's snapshot and /etc/kubernetes of before the
# upgrade, with the kubelet stopped; what they replace is kept in $aside. The other
# nodes are taken back through their kubelets.
roll_back_control_plane() {
  local aside manifest
  [ -e "$1/etcd-snapshot.db" ] || fail "no etcd snapshot of $KUBE_VERSION in $1"
  aside=/var/backups/rlark-kube-upgrade/failed-$from-$(date +%Y%m%d%H%M%S)
  install -d "$aside"
  # The kubelet stops the control plane when its manifests go.
  mv /etc/kubernetes/manifests "$aside/manifests"
  install -d /etc/kubernetes/manifests
  retry 60 2 "etcd is still running 2 min after its manifest was removed" ports_closed 2379 2380
  systemctl stop kubelet
  if [ -d /var/lib/etcd ]; then mv /var/lib/etcd "$aside/etcd"; fi
  manifest=$1/etc-kubernetes/manifests/etcd.yaml
  flag() { sed -n "s/^ *- --$1=//p" "$manifest"; }
  logged "$aside/etcd-restore.log" "etcd restore; the data directory of $from is $aside/etcd" \
    etcd_restore "$SOCKET" "$(sed -n 's/^ *image: //p' "$manifest")" "$1/etcd-snapshot.db" \
    "$(flag name)" "$(flag initial-cluster)" "$(flag initial-advertise-peer-urls)"
  stamp "etcd holds the snapshot taken before the upgrade from $KUBE_VERSION"
  cp -a /etc/kubernetes "$aside/etc-kubernetes"
  rm -rf /etc/kubernetes
  cp -a "$1/etc-kubernetes" /etc/kubernetes
  install -m 755 "$1/kubeadm" "$BIN/kubeadm"
}

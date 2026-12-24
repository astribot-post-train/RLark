#!/bin/sh
# upgrade.sh, PHASE=control: kubeadm upgrade apply on a control-plane node, kubeadm
# upgrade node on any other. Sourced by upgrade.sh.

phase_control() {
  local preflight
  phase_images
  keep_before_upgrade
  set --
  if [ -s "$keep/kubelet-overrides.yaml" ]; then
    patch_own_kubelet_settings
    set -- --patches "$keep/patches"
  fi
  install -m 755 "$B/bin/kubeadm" "$BIN/kubeadm"
  preflight=$(cgroup_v1)
  if [ -n "$preflight" ]; then set -- "$@" "--ignore-preflight-errors=$preflight"; fi
  if [ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ]; then
    logged "$keep/upgrade-node.log" "kubeadm upgrade node" kubeadm upgrade node "$@"
    stamp "node configuration at $KUBE_VERSION"
  elif [ "$(control_plane_versions)" = "$KUBE_VERSION" ]; then
    # Not upgraded again: that renews every certificate and starts etcd and the API server anew.
    stamp "control plane at $KUBE_VERSION already"
  else
    logged "$keep/upgrade-apply.log" "kubeadm upgrade apply" kubeadm upgrade apply "$KUBE_VERSION" --yes "$@"
    stamp "control plane at $KUBE_VERSION"
  fi
}

# patch_own_kubelet_settings: kubeadm, which writes the kubelet's configuration anew from the
# cluster's, is given this node's own settings as a patch.
patch_own_kubelet_settings() {
  install -d "$keep/patches"
  cp "$keep/kubelet-overrides.yaml" "$keep/patches/kubeletconfiguration+merge.yaml"
  stamp "kept from this node's kubelet configuration:" \
    "$(grep -v -E '^(apiVersion|kind):' "$keep/kubelet-overrides.yaml" | grep -E '^[a-zA-Z]' | cut -d: -f1 | tr '\n' ' ')"
}

# control_plane_versions: the versions this node's control-plane components run, one a line.
control_plane_versions() {
  sed -n 's/^ *image: .*\/kube-\(apiserver\|controller-manager\|scheduler\):\(.*\)$/\2/p' /etc/kubernetes/manifests/kube-*.yaml | sort -u
}
# keep_before_upgrade: what the rollback puts back, and what this node's kubelet configuration has
# that the cluster's does not. The first run of an upgrade keeps it, before it changes anything, and
# marks it once it is whole; what is there unmarked is of an earlier run: one that stopped while it kept
# this, one at the cluster's own version, or an upgrade that was rolled back.
keep_before_upgrade() {
  if [ ! -e "$keep/upgrading" ]; then
    (cd "$keep" && rm -rf kubeadm etc-kubernetes kubelet etcd-snapshot.db kubelet-overrides.yaml bin)
    cp -a "$BIN/kubeadm" "$keep/kubeadm"
    cp -a /etc/kubernetes "$keep/etc-kubernetes"
    install -d "$keep/kubelet"
    cp -a /var/lib/kubelet/config.yaml /var/lib/kubelet/kubeadm-flags.env "$keep/kubelet/"
    own_kubelet_settings as_node "$keep/cluster-kubelet.yaml" "$keep/kubelet-overrides.yaml"
    [ "$from" = "$KUBE_VERSION" ] || touch "$keep/upgrading"
  fi
  keep_etcd_snapshot
}
# keep_etcd_snapshot: the one upgrade-cluster.sh took just before it started this
# phase. A run that goes on after a failed one finds the control plane at
# KUBE_VERSION already: its snapshot is not of the state before the upgrade, and
# the one that is stays.
keep_etcd_snapshot() {
  local snapshot="/var/lib/etcd/rlark-snapshot-before-$KUBE_VERSION.db"
  [ -e "$snapshot" ] || return 0
  if grep -q "kube-apiserver:$KUBE_VERSION\$" /etc/kubernetes/manifests/kube-apiserver.yaml; then
    rm -f "$snapshot"
  else
    mv "$snapshot" "$keep/etcd-snapshot.db"
  fi
}

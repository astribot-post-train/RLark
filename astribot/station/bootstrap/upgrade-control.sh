#!/bin/sh
# upgrade.sh, PHASE=control: kubeadm upgrade apply on a control-plane node, kubeadm
# upgrade node on any other. Sourced by upgrade.sh.

phase_control() {
  phase_images
  keep_before_upgrade
  options=
  # kubeadm writes the kubelet's configuration anew from the cluster's.
  if [ -s "$keep/kubelet-overrides.yaml" ]; then
    install -d "$keep/patches"
    cp "$keep/kubelet-overrides.yaml" "$keep/patches/kubeletconfiguration+merge.yaml"
    options="--patches $keep/patches"
    stamp "kept from this node's kubelet configuration:" \
      "$(grep -v -E '^(apiVersion|kind):' "$keep/kubelet-overrides.yaml" | grep -E '^[a-zA-Z]' | cut -d: -f1 | tr '\n' ' ')"
  fi
  install -m 755 "$B/bin/kubeadm" "$BIN/kubeadm"
  preflight=$(cgroup_v1)
  if [ -n "$preflight" ]; then options="$options --ignore-preflight-errors=$preflight"; fi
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
  if [ ! -e "$keep/upgrading" ]; then
    (cd "$keep" && rm -rf kubeadm etc-kubernetes kubelet etcd-snapshot.db kubelet-overrides.yaml bin)
  fi
  [ "$from" = "$KUBE_VERSION" ] || touch "$keep/upgrading"
  [ -e "$keep/kubeadm" ] || cp -a "$BIN/kubeadm" "$keep/kubeadm"
  [ -d "$keep/etc-kubernetes" ] || cp -a /etc/kubernetes "$keep/etc-kubernetes"
  if [ ! -d "$keep/kubelet" ]; then
    install -d "$keep/kubelet"
    cp -a /var/lib/kubelet/config.yaml /var/lib/kubelet/kubeadm-flags.env "$keep/kubelet/"
  fi
  keep_etcd_snapshot
  if [ ! -e "$keep/kubelet-overrides.yaml" ]; then
    own_kubelet_settings as_node "$keep/cluster-kubelet.yaml" "$keep/kubelet-overrides.yaml"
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
    kubectl --kubeconfig /etc/kubernetes/admin.conf -n kube-system get configmap kubeadm-config -o jsonpath='{.data.ClusterConfiguration}'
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

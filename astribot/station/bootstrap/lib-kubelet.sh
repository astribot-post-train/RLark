#!/bin/sh
# The kubelet as a service of the machine, and its settings of this bundle. A file that
# is written anew sets kubelet_changed. Sourced after lib.sh by install.sh, control-plane.sh and upgrade.sh.

# kubelet_settings: what every node's kubelet is told, as a drop-in. Swap
# stays on for the machine's own software; pods get none. Images are pulled
# four at a time: one after the other, a node that lost its images (a disk
# that was full) waits for the largest before it has the smallest.
kubelet_settings() {
  cat > "$B/10-rlark.conf" <<CONF
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
failSwapOn: false
memorySwap:
  swapBehavior: NoSwap
serializeImagePulls: false
maxParallelImagePulls: 4
CONF
  if update_file "$B/10-rlark.conf" /etc/kubernetes/kubelet.conf.d/10-rlark.conf; then kubelet_changed=yes; fi
}

# own_kubelet_settings KUBECTL CLUSTER_FILE PATCH_FILE: what this node's kubelet
# configuration has that its cluster's does not, as a patch for kubeadm. The cluster's,
# asked by KUBECTL, is kept in CLUSTER_FILE. PATCH_FILE is there only once the cluster
# answered: an upgrade that is run again takes the one it finds for complete.
own_kubelet_settings() {
  $1 -n kube-system get configmap kubelet-config -o jsonpath='{.data.kubelet}' > "$2"
  "$B/station-bootstrap" kubelet-overrides /var/lib/kubelet/config.yaml "$2" > "$3"
}

# cgroup_v1: from 1.35 a kubelet does not start on cgroup v1 unless told, and
# kubeadm's system verification fails there. On a machine still on v1 a
# drop-in tells the kubelet, and the check kubeadm is to skip is printed (for
# ignorePreflightErrors).
CGROUP_V1_CONF=/etc/kubernetes/kubelet.conf.d/90-rlark-cgroup-v1.conf
cgroup_v1() {
  [ "$(stat -fc %T /sys/fs/cgroup)" != cgroup2fs ] || return 0
  install -d "${CGROUP_V1_CONF%/*}"
  cat > "$CGROUP_V1_CONF" <<CONF
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
failCgroupV1: false
CONF
  echo SystemVerification
}

# kubelet_unit: the kubelet of the bundle as a service that reads drop-ins
# from /etc/kubernetes/kubelet.conf.d.
kubelet_unit() {
  install -d /etc/kubernetes/kubelet.conf.d /etc/systemd/system/kubelet.service.d
  kubelet_settings
  # Pods get the name servers the tunnel service keeps: the site's where
  # its network declares them (SiteNetwork, sites, dns), else the machine's
  # own. A robot's computer has none of its own to give.
  dns=/etc/kubernetes/kubelet.conf.d/15-rlark-dns.conf
  if [ ! -e $dns ]; then
    cat > $dns <<CONF
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
resolvConf: /etc/rlark/station/resolv.conf
CONF
    kubelet_changed=yes
  fi
  cat > "$B/kubelet.service" <<UNIT
[Unit]
Description=RLark kubelet
After=network-online.target containerd-fleet.service rlark-station-gateway.service
Wants=network-online.target rlark-station-gateway.service

[Service]
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
UNIT
  # How the kubelet starts is in a drop-in read last: a distribution's or an earlier installation's may set ExecStart.
  cat > "$B/zz-rlark.conf" <<UNIT
[Service]
Environment="KUBELET_KUBECONFIG_ARGS=--bootstrap-kubeconfig=/etc/kubernetes/bootstrap-kubelet.conf --kubeconfig=/etc/kubernetes/kubelet.conf"
Environment="KUBELET_CONFIG_ARGS=--config=/var/lib/kubelet/config.yaml --config-dir=/etc/kubernetes/kubelet.conf.d"
EnvironmentFile=-/var/lib/kubelet/kubeadm-flags.env
ExecStart=
ExecStart=/opt/rlark/bin/kubelet \$KUBELET_KUBECONFIG_ARGS \$KUBELET_CONFIG_ARGS \$KUBELET_KUBEADM_ARGS
UNIT
  rewritten=
  if update_file "$B/kubelet.service" /etc/systemd/system/kubelet.service; then rewritten=yes; fi
  if update_file "$B/zz-rlark.conf" /etc/systemd/system/kubelet.service.d/zz-rlark.conf; then rewritten=yes; fi
  if [ -n "$rewritten" ]; then
    systemctl daemon-reload
    kubelet_changed=yes
  fi
  systemctl enable kubelet >/dev/null 2>&1
}

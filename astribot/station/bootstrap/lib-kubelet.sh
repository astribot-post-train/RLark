#!/bin/sh
# The kubelet as a service of the machine, and its settings of this bundle. A file that is written anew
# sets kubelet_changed. Sourced after lib.sh by install.sh, control-plane.sh, upgrade.sh and upgrade-watchdog.sh.

# kubelet_binary: the program kubelet.service runs, or nothing.
kubelet_binary() { systemctl show kubelet -p ExecStart --value 2>/dev/null | sed -n 's/.*path=\([^ ;]*kubelet\) .*/\1/p'; }
# kubelet_version BINARY: the Kubernetes version of a kubelet.
kubelet_version() { "$1" --version | awk '{print $2}'; }
# kubelet_healthy: the node's kubelet answers its local health probe.
kubelet_healthy() { curl -fsS -m 2 http://127.0.0.1:10248/healthz >/dev/null 2>&1; }
# restore_kubelet KEEP BIN: the programs an upgrade kept in KEEP (none before its kubelet phase, no kubectl
# of a node without one) are in BIN again, and the kubelet has its configuration of then.
restore_kubelet() {
  for program in kubelet kubectl; do
    if [ -e "$1/bin/$program" ]; then replace_binary "$1/bin/$program" "$2/$program"; fi
  done
  cp -a "$1/kubelet/config.yaml" "$1/kubelet/kubeadm-flags.env" /var/lib/kubelet/
}

KUBELET_CONF_D=/etc/kubernetes/kubelet.conf.d
# kubelet_drop_in FILE: FILE holds the settings on standard input, which the kubelet reads when it starts.
kubelet_drop_in() {
  drop_in=$(printf 'apiVersion: kubelet.config.k8s.io/v1beta1\nkind: KubeletConfiguration\n' && cat)
  [ "$(cat "$1" 2>/dev/null)" != "$drop_in" ] || return 0
  install -d "${1%/*}"
  printf '%s\n' "$drop_in" > "$1" || fail "write $1"
  kubelet_changed=yes
}

# kubelet_settings: what every node's kubelet is told, as a drop-in. Swap
# stays on for the machine's own software; pods get none. Images are pulled
# four at a time: one after the other, a node that lost its images (a disk
# that was full) waits for the largest before it has the smallest.
kubelet_settings() {
  kubelet_drop_in $KUBELET_CONF_D/10-rlark.conf <<CONF
failSwapOn: false
memorySwap:
  swapBehavior: NoSwap
serializeImagePulls: false
maxParallelImagePulls: 4
CONF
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
CGROUP_V1_CONF=$KUBELET_CONF_D/90-rlark-cgroup-v1.conf
cgroup_v1() {
  [ "$(stat -fc %T /sys/fs/cgroup)" != cgroup2fs ] || return 0
  kubelet_drop_in "$CGROUP_V1_CONF" <<CONF
failCgroupV1: false
CONF
  echo SystemVerification
}

# kubelet_unit: the kubelet of the bundle as a service that reads drop-ins
# from KUBELET_CONF_D.
kubelet_unit() {
  install -d /etc/systemd/system/kubelet.service.d
  kubelet_settings
  # Pods get the name servers the tunnel service keeps: the site's where its
  # network declares them (SiteNetwork, sites, dns), else the machine's own. A
  # robot's computer has none of its own to give.
  kubelet_drop_in $KUBELET_CONF_D/15-rlark-dns.conf <<CONF
resolvConf: /etc/rlark/station/resolv.conf
CONF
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
Environment="KUBELET_CONFIG_ARGS=--config=/var/lib/kubelet/config.yaml --config-dir=$KUBELET_CONF_D"
EnvironmentFile=-/var/lib/kubelet/kubeadm-flags.env
ExecStart=
ExecStart=/opt/rlark/bin/kubelet \$KUBELET_KUBECONFIG_ARGS \$KUBELET_CONFIG_ARGS \$KUBELET_KUBEADM_ARGS
UNIT
  if update_units kubelet.service kubelet.service.d/zz-rlark.conf; then
    systemctl daemon-reload
    kubelet_changed=yes
  fi
  systemctl enable kubelet >/dev/null 2>&1
}

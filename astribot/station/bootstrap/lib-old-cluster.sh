#!/bin/sh
# A machine that is a node leaves its cluster, and goes back into it: what made it one is kept
# in a directory. Sourced after lib.sh by install.sh and control-plane.sh.

# kube_reset SOCKET LOG [WHAT]: the kubelet stopped, the node's Kubernetes
# state reset with the runtime at SOCKET, and its CNI configuration gone; a
# failure is reported as WHAT.
kube_reset() {
  systemctl stop kubelet 2>/dev/null || true
  logged "$2" "${3:-kubeadm reset}; its log is $2" "$B/bin/kubeadm" reset --force ${1:+--cri-socket "unix://$1"}
  rm -rf /etc/cni/net.d/*
}

# api_server KUBECONFIG: the API server it is for.
api_server() { sed -n 's/^ *server: *//p' "$1" 2>/dev/null | head -1; }

# keep_old_cluster DIR: what makes this machine a node of the cluster it is in, kept before it
# leaves, in DIR (control-plane.sh leave; install.sh, RLARK_MIGRATE).
keep_old_cluster() {
  rm -rf "$1" && install -d "$1/kubelet" "$1/units"
  cp -a /etc/kubernetes "$1/etc-kubernetes"
  cp -a /var/lib/kubelet/config.yaml /var/lib/kubelet/kubeadm-flags.env /var/lib/kubelet/pki "$1/kubelet/"
  if [ -e /etc/systemd/system/kubelet.service ]; then cp -a /etc/systemd/system/kubelet.service "$1/units/"; fi
  if [ -d /etc/systemd/system/kubelet.service.d ]; then cp -a /etc/systemd/system/kubelet.service.d "$1/units/"; fi
  if [ -d /etc/cni/net.d ]; then cp -a /etc/cni/net.d "$1/cni-net.d"; fi
  if systemctl is-enabled rlark-station-gateway >/dev/null 2>&1; then touch "$1/had-host-gateway"; fi
}
# restore_old_cluster DIR: that put back, and the old kubelet started with its old identity.
restore_old_cluster() {
  rm -f /etc/systemd/system/kubelet.service /etc/systemd/system/kubelet.service.d/zz-rlark.conf
  if [ -e "$1/units/kubelet.service" ]; then cp -a "$1/units/kubelet.service" /etc/systemd/system/; fi
  if [ -d "$1/units/kubelet.service.d" ]; then
    rm -rf /etc/systemd/system/kubelet.service.d
    cp -a "$1/units/kubelet.service.d" /etc/systemd/system/
  fi
  rm -rf /etc/kubernetes && cp -a "$1/etc-kubernetes" /etc/kubernetes
  install -d /var/lib/kubelet && cp -a "$1/kubelet/." /var/lib/kubelet/
  # The directory itself stays: the container runtime watches it, and would
  # never see what is written into a new one in its place.
  if [ -d "$1/cni-net.d" ]; then
    install -d /etc/cni/net.d
    rm -rf /etc/cni/net.d/*
    cp -a "$1/cni-net.d/." /etc/cni/net.d/
  fi
  # The old cluster's own gateway pod takes the tunnel again.
  [ -e "$1/had-host-gateway" ] || systemctl disable --now rlark-station-gateway >/dev/null 2>&1 || true
  systemctl daemon-reload
  systemctl start kubelet
}

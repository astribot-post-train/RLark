#!/bin/sh
# control-plane.sh: kubeadm init, and the snapshot a control plane that replaces another
# is made from: that one's data and keys. Sourced by control-plane.sh.

# newest_snapshot DIR: the newest snapshot of a control plane's snapshot service in DIR.
newest_snapshot() { ls -1t "$1"/etcd-*.db 2>/dev/null | head -1; }
# trusts_ca_of DIR: the snapshots in DIR are of the cluster this machine is a node of.
trusts_ca_of() { [ -e $K/pki/ca.crt ] && tar -xOf "$1/pki.tar" pki/ca.crt 2>/dev/null | cmp -s - $K/pki/ca.crt; }

# handed_over_snapshot: the control plane that was handed over to this node gives it its
# last snapshot and the cluster's keys, for this node's kubelet certificate. It
# may be asked before it is handed over: this waits (move-control-plane.sh hands
# it over once the pre-flight has passed here).
handed_over_snapshot() {
  if [ -z "${FROM_CONTROL_PLANE:-}" ] || initialized; then return 0; fi
  fetched() {
    [ -e $HANDOVER/pki.tar ] ||
      "$B/station-bootstrap" snapshot-fetch "$FROM_CONTROL_PLANE:6444" "$name" $HANDOVER 2> "$B/handover.log"
  }
  wait_for 120 5 fetched ||
    fail "the control plane at $FROM_CONTROL_PLANE has not given this node its snapshot after 10 min" \
      "($(tail -1 "$B/handover.log")): it does once it is handed over to this node (control-plane handover with" \
      "SUCCESSOR=$node)"
}

# component_patches: kubeadm's patches with the requests and limits of RESOURCES.
component_patches() {
  echo "$RESOURCES" | while read -r component cpu cpus_limit memory memory_limit; do
    cat > "$S/patches/$component+strategic.yaml" <<PATCH
spec:
  containers:
  - name: $component
    resources:
      requests: {cpu: $cpu, memory: ${memory}Mi}
      limits: {cpu: "$cpus_limit", memory: ${memory_limit}Mi}
PATCH
  done
}

# kubeadm_config SOCKET SKIP: kubeadm's configuration, with the preflight check SKIP ignored if
# one is named, and patches (the components' resources, this node's own kubelet settings).
# The node is reached at the name and its tunnel address only: an address of the machine's
# own network in a certificate or in etcd's URLs would tie the control plane to that network.
kubeadm_config() {
  rm -rf "$S/patches" && install -d "$S/patches"
  component_patches
  if [ -s "$S/kubelet-overrides.yaml" ]; then
    cp "$S/kubelet-overrides.yaml" "$S/patches/kubeletconfiguration+merge.yaml"
  fi
  local skipped="Swap, FileExisting-conntrack, FileExisting-socat${2:+, $2}"
  if [ -n "$(snapshots_from)" ]; then skipped="$skipped, DirAvailable--var-lib-etcd"; fi
  cat > "$S/kubeadm.yaml" <<KUBEADM
apiVersion: kubeadm.k8s.io/v1beta4
kind: InitConfiguration
localAPIEndpoint: {advertiseAddress: "$ADDRESS", bindPort: 6443}
nodeRegistration:
  name: "$NODE_NAME"
  criSocket: unix://$1
  ignorePreflightErrors: [$skipped]
  kubeletExtraArgs:
  - {name: node-ip, value: "$ADDRESS"}
  - {name: node-labels, value: "station.rlark.io/network=host"}
patches: {directory: "$S/patches"}
---
apiVersion: kubeadm.k8s.io/v1beta4
kind: ClusterConfiguration
kubernetesVersion: $VERSION
controlPlaneEndpoint: "$name:6443"
networking: {podSubnet: "$POD_SUBNET", serviceSubnet: "$SERVICE_SUBNET"}
apiServer:
  certSANs: ["$name", "$ADDRESS", "$NODE_NAME"]
# Pods that have ended (evicted ones above all) are removed beyond a hundred,
# not beyond Kubernetes' 12500.
controllerManager:
  extraArgs:
  - {name: terminated-pod-gc-threshold, value: "100"}
etcd:
  local:
    serverCertSANs: ["$name", "$ADDRESS"]
    peerCertSANs: ["$name", "$ADDRESS"]
KUBEADM
}

# take_over_snapshot SOCKET DIR: the newest snapshot in DIR, with the cluster's own CAs and service-account keys: every
# node's kubelet and every token go on being valid. The certificates are issued anew by kubeadm, for this machine.
# etcd becomes a cluster of this one member.
take_over_snapshot() {
  local snapshot etcd_image
  snapshot=$(newest_snapshot "$2")
  etcd_image=$(kubeadm config images list --kubernetes-version "$VERSION" 2>/dev/null | grep '/etcd:')
  install -d $K
  tar -xpf "$2/pki.tar" -C $K
  rm -rf /var/lib/etcd
  logged "$S/etcd-restore.log" "etcd restore from $snapshot" \
    etcd_restore "$1" "$etcd_image" "$snapshot" --name "$NODE_NAME" \
    --initial-cluster "$NODE_NAME=https://$ADDRESS:2380" --initial-advertise-peer-urls "https://$ADDRESS:2380"
  basename "$snapshot" > "$S/from-snapshot"
  touch "$S/restart-network"
  stamp "etcd holds $(basename "$snapshot") of $2"
}

# kubeadm_init SOCKET SKIP: a control plane at the bundle's version, once (kubeadm_config).
# A run that stopped inside it is started over.
kubeadm_init() {
  local again token
  if initialized; then return 0; fi
  if [ -e "$S/init-started" ]; then
    stamp "an earlier run stopped inside kubeadm init: starting it over"
    kube_reset "$1" "$S/reset.log"
  fi
  kubeadm_config "$1" "$2"
  touch "$S/init-started"
  if [ -n "$(snapshots_from)" ]; then take_over_snapshot "$1" "$(snapshots_from)"; fi
  again="Run the same command again to start it over, or with undo to go back"
  logged "$S/init.log" "kubeadm init; its log is $S/init.log. $again" \
    kubeadm init --config "$S/kubeadm.yaml"
  # Nodes join with a token Station API makes for each of them; none is left standing.
  for token in $(kubeadm token list -o jsonpath='{.token}{"\t"}{.description}{"\n"}' |
    grep "generated by 'kubeadm init'" | cut -f1); do
    kubeadm token delete "$token" >/dev/null
  done
  made_with > "$S/cluster"
  date > "$S/initialized"
  changed=init
  stamp "kubeadm init done: the API answers at https://$name:6443"
}

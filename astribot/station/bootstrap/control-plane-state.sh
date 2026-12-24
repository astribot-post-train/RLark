#!/bin/sh
# What every part of control-plane.sh knows of the machine and of what it was asked for. Sourced
# by control-plane.sh after the other parts. Set later than here, by the steps:
#   SOCKET           the container runtime of the kubelet: found (runtime_socket; handover and undo read S/socket)
#                    or made (install_runtime)
#   changed          what a step changed on the machine; empty at the end of a run that found everything as it is to be
#   kubelet_changed  the kubelet's unit or settings were written anew (lib-kubelet.sh): it is to be restarted
#   name, NODE_NAME  handover, resume and undo take them from S: they are not asked for again

# What a run leaves for a later one, for handover, resume and undo:
#   name, snapshot-dir      CONTROL_PLANE_NAME and ETCD_SNAPSHOT_DIR
#   socket, images          the runtime the kubelet uses, and the bundle whose images it was given
#   leaving, left           the machine is leaving its old cluster; it has left it
#   old-cluster, old-bin    what made it a node there (lib-old-cluster.sh), and its kubelet's directory
#   took-over               the cluster it left is the one whose control plane it takes over
#   kubelet-overrides.yaml  the settings of its own its kubelet had there
#   init-started            kubeadm init was started: a run that finds this without "initialized" starts it over
#   initialized, cluster    kubeadm init is done, and what the control plane was made with (made_with)
#   from-snapshot           the snapshot etcd was made from
#   restart-network         kube-proxy and Calico still hold the old control plane's address
#   manifests               the manifests as they were applied last
#   held                    the static pods a handover took from the kubelet
#   handed-over             when it was handed over; last-snapshot is what the snapshot service said then
S=/var/lib/rlark/control-plane
OLD=$S/old-cluster
initialized() { [ -e "$S/initialized" ]; }
# Where the snapshot of the control plane handed over to this node is put.
HANDOVER=/var/lib/rlark/control-plane-handover
K=/etc/kubernetes
changed=

: "${WORKLOADS:=no}" "${TUNNEL_INTERFACE:=st-wg0}" "${POD_MTU:=1360}"
: "${ETCD_SNAPSHOT_DIR:=/var/backups/rlark-etcd}" "${ETCD_SNAPSHOT_KEEP:=14}"
name=${CONTROL_PLANE_NAME:-}
VERSION=$("$B/bin/kubeadm" version -o short)

# The machine as it is: the node it is already (else the one it will be), its kubelet, and its address
# in the site tunnel, which every other node reaches the control plane at.
node=$(node_name)
NODE_NAME=${NODE_NAME:-$node}
kubelet=$(kubelet_binary)
ADDRESS=$(tunnel_address | head -1)

# adm: the cluster this machine is the control plane of, asked as its administrator.
adm() { kubectl --kubeconfig $K/admin.conf "$@"; }
# old: the cluster the machine is a node of, asked as its kubelet.
old() { "$B/bin/kubectl" --kubeconfig $K/kubelet.conf "$@"; }
# What the control plane was made with: running this again does not change it.
made_with() { echo "name=$name pods=$POD_SUBNET services=$SERVICE_SUBNET address=$ADDRESS node=$NODE_NAME"; }

# snapshots_from: the directory of the snapshot this control plane is made from, if it takes another's place;
# own_cluster: yes when that is the control plane of the very cluster this machine is a node of. One that hands
# over gives its snapshot to a node of its own only: both ends show a certificate of the cluster's CA (one that is
# on the machine already is compared with it by preflight_handed_over).
snapshots_from=${FROM_SNAPSHOT:-} own_cluster=
if [ -n "${FROM_CONTROL_PLANE:-}" ]; then
  own_cluster=yes
  if ! initialized; then snapshots_from=$HANDOVER; fi
elif [ -n "$snapshots_from" ] && trusts_ca_of "$snapshots_from"; then
  own_cluster=yes
fi

# cpu request, cpu limit, memory request and limit (Mi) of the four static
# pods: enough for a site of a hundred nodes, and no more than a workstation
# can give beside its desktop. The API server's watch caches grow when a whole
# site changes hands at once (every Node deleted and made again).
RESOURCES='kube-apiserver 250m 2 1024 6144
etcd 100m 1 384 1536
kube-controller-manager 100m 1 192 1024
kube-scheduler 50m 500m 96 512'

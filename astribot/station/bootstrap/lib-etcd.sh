#!/bin/sh
# etcd of a kubeadm control plane. Sourced by control-plane.sh and upgrade.sh on the machine,
# and by the scripts of ../hack where the cluster is administered from.

# etcdctl_by KUBECTL NODE ARGS...: etcdctl in the etcd pod of the control-plane node NODE;
# KUBECTL is the caller's command for its cluster.
etcdctl_by() {
  local kubectl="$1" pod="etcd-$2"; shift 2
  $kubectl -n kube-system exec "$pod" -- etcdctl --cacert /etc/kubernetes/pki/etcd/ca.crt \
    --cert /etc/kubernetes/pki/etcd/server.crt --key /etc/kubernetes/pki/etcd/server.key "$@"
}
# etcdctl NODE ARGS...: the same on NODE itself, as the cluster's administrator.
etcdctl() {
  local node="$1"; shift
  etcdctl_by "kubectl --kubeconfig /etc/kubernetes/admin.conf" "$node" --endpoints https://127.0.0.1:2379 "$@"
}

# etcd_restore SOCKET IMAGE SNAPSHOT MEMBER_FLAG...: /var/lib/etcd made from the file SNAPSHOT
# by the etcdutl of IMAGE, with the runtime at SOCKET, for the member the flags name (--name,
# --initial-cluster, --initial-advertise-peer-urls). The revision is raised past anything a client
# has seen: a kubelet that holds a later resource version than the snapshot's would otherwise wait
# for it for ever.
etcd_restore() {
  local socket="$1" image="$2" snapshot="$3"; shift 3
  "$(ctr_of "$socket")" -a "$socket" -n k8s.io run --rm \
    --mount "type=bind,src=/var/lib,dst=/var/lib,options=rbind:rw" \
    --mount "type=bind,src=$(dirname "$snapshot"),dst=/from,options=rbind:ro" \
    "$image" rlark-etcd-restore etcdutl snapshot restore "/from/$(basename "$snapshot")" --data-dir /var/lib/etcd \
    --bump-revision 1000000000 --mark-compacted "$@"
}

#!/bin/sh
# etcd of a kubeadm control plane. Sourced by control-plane.sh and upgrade.sh on the machine,
# and by the scripts of ../hack where the cluster is administered from.

# etcdctl_by KUBECTL NODE ARGS...: etcdctl in the etcd pod of the control-plane node NODE;
# KUBECTL is the caller's command for its cluster.
etcdctl_by() {
  etcd_kubectl=$1 etcd_pod=etcd-$2; shift 2
  $etcd_kubectl -n kube-system exec "$etcd_pod" -- etcdctl --cacert /etc/kubernetes/pki/etcd/ca.crt \
    --cert /etc/kubernetes/pki/etcd/server.crt --key /etc/kubernetes/pki/etcd/server.key "$@"
}
# etcdctl NODE ARGS...: the same on NODE itself, as the cluster's administrator.
etcdctl() {
  etcd_node=$1; shift
  etcdctl_by "kubectl --kubeconfig /etc/kubernetes/admin.conf" "$etcd_node" --endpoints https://127.0.0.1:2379 "$@"
}

# keep_etcd NODE DIR: a snapshot of etcd on NODE itself, as DIR/etcd-snapshot.db. etcd writes it where its
# pod has a directory of the machine.
keep_etcd() {
  logged "$2/etcd-snapshot.log" "etcd snapshot" etcdctl "$1" snapshot save /var/lib/etcd/rlark-snapshot-kept.db
  mv /var/lib/etcd/rlark-snapshot-kept.db "$2/etcd-snapshot.db"
}

# etcd_restore IMAGE SNAPSHOT NAME CLUSTER PEER_URLS: /var/lib/etcd made from the
# file SNAPSHOT by the etcdutl of IMAGE, with the runtime at SOCKET. The revision
# is raised past anything a client has seen: a kubelet that holds a later resource
# version than the snapshot's would otherwise wait for it for ever.
etcd_restore() {
  "$(ctr_of "$SOCKET")" -a "$SOCKET" -n k8s.io run --rm \
    --mount "type=bind,src=/var/lib,dst=/var/lib,options=rbind:rw" \
    --mount "type=bind,src=$(dirname "$2"),dst=/from,options=rbind:ro" \
    "$1" rlark-etcd-restore etcdutl snapshot restore "/from/$(basename "$2")" --data-dir /var/lib/etcd \
    --bump-revision 1000000000 --mark-compacted \
    --name "$3" --initial-cluster "$4" --initial-advertise-peer-urls "$5"
}

#!/bin/sh
# A snapshot of this control plane's etcd into ETCD_SNAPSHOT_DIR and, beside it,
# the cluster's CAs and service-account keys (pki.tar, root only): what another
# machine needs to take this one's place. The newest ETCD_SNAPSHOT_KEEP snapshots
# stay. control-plane.sh installs it as /opt/rlark/bin/rlark-etcd-snapshot with
# the settings SOCKET, CTR, ETCD_SNAPSHOT_DIR and ETCD_SNAPSHOT_KEEP before it.
set -eu
umask 077
DATA=/var/lib/etcd
in_runtime() { "$CTR" -a "$SOCKET" -n k8s.io "$@"; }
etcd_image=$(in_runtime images ls -q | grep '/etcd:' | sort -V | tail -1)
# Asked of etcd itself, not through the API: the last snapshot of a control
# plane that is handed over is taken when its API has stopped.
in_runtime run --rm --net-host \
  --mount type=bind,src=/etc/kubernetes/pki/etcd,dst=/pki,options=rbind:ro --mount type=bind,src=$DATA,dst=$DATA,options=rbind:rw \
  "$etcd_image" rlark-etcd-snapshot etcdctl --endpoints https://127.0.0.1:2379 \
  --cacert /pki/ca.crt --cert /pki/server.crt --key /pki/server.key \
  snapshot save $DATA/rlark-snapshot.db > "$ETCD_SNAPSHOT_DIR/snapshot.log" 2>&1 ||
  { cat "$ETCD_SNAPSHOT_DIR/snapshot.log" >&2; exit 1; }
# Under their names only once they are whole.
snapshot=$ETCD_SNAPSHOT_DIR/etcd-$(date +%Y%m%d-%H%M%S).db
mv $DATA/rlark-snapshot.db "$snapshot.part"
mv "$snapshot.part" "$snapshot"
tar -cpf "$ETCD_SNAPSHOT_DIR/pki.tar.part" -C /etc/kubernetes \
  pki/ca.crt pki/ca.key pki/sa.key pki/sa.pub pki/front-proxy-ca.crt pki/front-proxy-ca.key pki/etcd/ca.crt pki/etcd/ca.key
mv "$ETCD_SNAPSHOT_DIR/pki.tar.part" "$ETCD_SNAPSHOT_DIR/pki.tar"
ls -1t "$ETCD_SNAPSHOT_DIR"/etcd-*.db | tail -n +$((ETCD_SNAPSHOT_KEEP + 1)) | xargs -r rm -f
echo "${snapshot##*/} $(du -h "$snapshot" | cut -f1)"

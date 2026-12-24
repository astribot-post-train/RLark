#!/bin/sh
# upgrade.sh, PHASE=certs: certificates issued anew for a control-plane node
# whose address changed since its cluster was made. It serves a control plane
# made by hand with kubeadm init (the cloud GPU cluster's); one control-plane.sh
# made names its addresses. Sourced by upgrade.sh.
M=/etc/kubernetes/manifests P=/etc/kubernetes/pki

phase_certs() {
  if [ ! -e $M/kube-apiserver.yaml ]; then
    stamp "not a control-plane node: no certificates to look at"
    return 0
  fi
  # What the node is reached at: where its API server and its etcd say they
  # are (the manifests are what an address change is made in), and its
  # address in the station's tunnel, which no kubeadm configuration names.
  endpoint=$(sed -n 's/^ *kubeadm.kubernetes.io\/kube-apiserver.advertise-address.endpoint: *//p' $M/kube-apiserver.yaml)
  client=$(sed -n 's/^ *kubeadm.kubernetes.io\/etcd.advertise-client-urls: *//p' $M/etcd.yaml)
  peer=$(sed -n 's/^ *- --initial-advertise-peer-urls=//p' $M/etcd.yaml)
  TUNNEL_INTERFACE=${TUNNEL_INTERFACE:-st-wg0}
  tunnel=$(tunnel_ip)
  install -d "$WATCH"
  admin get configmap kubeadm-config -o jsonpath='{.data.ClusterConfiguration}' > "$WATCH/ClusterConfiguration.before.yaml"
  etcd_addresses=$(echo "$client,$peer" | tr , '\n' | sed 's#^https://##; s#:[0-9]*$##')
  lacking=$("$B/station-bootstrap" cert-sans "$WATCH/ClusterConfiguration.before.yaml" $P "$WATCH/ClusterConfiguration" \
    "${endpoint%:*}" $etcd_addresses $tunnel) || fail "the certificates in $P cannot be compared with this node's addresses"
  if [ -n "$lacking" ]; then reissue_certs "$lacking" "$endpoint" "$client"; fi
  corrected=$(correct_peer_address "$peer")
  if [ -n "$corrected" ]; then echo "$corrected"; fi
  [ -n "$lacking$corrected" ] || stamp "the certificates name every address of this node: nothing to do"
}

# correct_peer_address PEER: etcd knows this node's member at PEER, the address it is
# started with; what it had to change is printed. At another one (the address of the day
# the cluster was made) a member joining later could not reach it.
correct_peer_address() {
  peer=$1
  member=$(etcdctl "$node" member list | grep ", $(sed -n 's/^ *- --name=//p' $M/etcd.yaml), ")
  registered=$(echo "$member" | cut -d, -f4 | tr -d ' ')
  if [ "$registered" != "$peer" ]; then
    etcdctl "$node" member update "${member%%,*}" --peer-urls="$peer" >/dev/null
    stamp "etcd member ${member%%,*}: peer address $registered -> $peer"
  fi
}

# reissue_certs LACKING ENDPOINT CLIENT: the certificates of LACKING (a line each, cert-sans)
# issued anew by kubeadm, everything kept first, and etcd (at CLIENT) and the API server (at
# ENDPOINT) restarted on them.
reissue_certs() {
  lacking=$1 endpoint=$2 client=$3
  echo "$lacking" | while read -r line; do stamp "$line"; done
  dir=/var/backups/rlark-kube-upgrade/certs-$(date +%Y%m%d%H%M%S)
  keep_before_reissue "$dir" "$endpoint" "$client"
  for crt in $(echo "$lacking" | cut -d' ' -f1); do reissue_cert "$crt" "$dir"; done
  stamp "issued anew by kubeadm $(kubeadm version -o short): $(echo "$lacking" | cut -d' ' -f1 | tr '\n' ' ')"
  # The names go into the cluster's kubeadm configuration: kubeadm issues a
  # certificate from it whenever it makes one anew.
  admin create configmap kubeadm-config --from-file="ClusterConfiguration=$WATCH/ClusterConfiguration" --dry-run=client -o yaml |
    admin replace -f - >/dev/null
  restart_on_new_certs "$endpoint" "$client" "sh $dir/undo.sh"
}

# keep_before_reissue DIR ENDPOINT CLIENT: /etc/kubernetes, etcd and the kubeadm configuration
# as they are, in DIR, with the script undo.sh there that puts the old certificates back.
keep_before_reissue() {
  dir=$1 endpoint=$2 client=$3
  install -d -m 700 "$dir" "$dir/replaced"
  # Without kubeadm's own copies of etcd from earlier upgrades.
  (umask 077 && tar -cpf "$dir/etc-kubernetes.tar" -C / --exclude=etc/kubernetes/tmp etc/kubernetes)
  logged "$dir/etcd-snapshot.log" "etcd snapshot" etcdctl "$node" snapshot save /var/lib/etcd/rlark-snapshot-before-certs.db
  mv /var/lib/etcd/rlark-snapshot-before-certs.db "$dir/etcd-snapshot.db"
  cp "$WATCH/ClusterConfiguration.before.yaml" "$dir/"
  # kubeadm would take the node's name and address from the hostname and the
  # default route; they are the ones the node has in the cluster.
  {
    cat <<INIT
apiVersion: $(sed -n 's/^apiVersion: //p' "$WATCH/ClusterConfiguration")
kind: InitConfiguration
localAPIEndpoint: {advertiseAddress: "${endpoint%:*}", bindPort: ${endpoint##*:}}
nodeRegistration: {name: "$node", criSocket: "unix://$SOCKET"}
---
INIT
    cat "$WATCH/ClusterConfiguration"
  } > "$dir/kubeadm.yaml"
  # Only the certificates are taken out of the archive on the way back: the
  # kubelet makes every static pod anew whose manifest is written again.
  cat > "$dir/undo.sh" <<UNDO
#!/bin/sh
. $B/lib.sh
tar -xpf $dir/etc-kubernetes.tar -C / etc/kubernetes/pki && kill \$(port_pid ${client##*:}) \$(port_pid ${endpoint##*:})
UNDO
  stamp "kept in $dir: /etc/kubernetes (etc-kubernetes.tar), etcd (etcd-snapshot.db), the cluster's kubeadm" \
    "configuration (ClusterConfiguration.before.yaml)"
  stamp "to put the old certificates back, as root on this node (the kubelet starts etcd and the API server again, the" \
    "API is away for about a minute; the names stay in the kubeadm configuration): sh $dir/undo.sh"
}

# reissue_cert CRT DIR: kubeadm keeps a certificate it finds, so the old one is moved
# away first, into DIR. etcd reads its certificate from the file for every connection: no
# failure may leave the node without it.
reissue_cert() {
  dir=$2
  phase=$(echo "${1%.crt}" | tr / -) issue_log=$dir/kubeadm-$(basename "$1").log
  mv "$P/$1" "$P/${1%.crt}.key" "$dir/replaced/"
  if ! kubeadm init phase certs "$phase" --config "$dir/kubeadm.yaml" > "$issue_log" 2>&1; then
    tar -xpf "$dir/etc-kubernetes.tar" -C / etc/kubernetes/pki
    tail -15 "$issue_log" >&2
    fail "kubeadm init phase certs for $1; the old certificates are back"
  fi
}

# restart_on_new_certs ENDPOINT CLIENT WAY_BACK: a static pod's container is started again by
# the kubelet when its process ends, at once or, one that was started not long ago, up to five
# minutes later; etcd first, the API server does not come up without it.
restart_on_new_certs() {
  endpoint=$1 client=$2 back=$3
  t0=$(date +%s)
  old=$(port_pid "${client##*:}"); kill "$old"
  while kill -0 "$old" 2>/dev/null; do sleep 1; done
  retry 330 1 "etcd does not answer at $client 330 s after it was stopped to load the new certificates. Back: $back" \
    curl -fsS -m 2 --cacert $P/etcd/ca.crt --cert $P/etcd/healthcheck-client.crt --key $P/etcd/healthcheck-client.key "$client/health"
  stamp "etcd answers at $client, the address it advertises, $(( $(date +%s) - t0 )) s after it was stopped"
  t0=$(date +%s)
  # The API server closes its port at once and then waits a minute for
  # its watchers to leave: it is not waited for.
  old=$(port_pid "${endpoint##*:}"); kill "$old"
  sleep 3
  kill -9 "$old" 2>/dev/null || true
  retry 330 1 "the API server is not ready at $endpoint 330 s after it was stopped to load the new certificate. Back: $back" \
    curl -fsS -m 2 --cacert $P/ca.crt "https://$endpoint/readyz"
  stamp "the API server is ready at $endpoint $(( $(date +%s) - t0 )) s after it was stopped"
}

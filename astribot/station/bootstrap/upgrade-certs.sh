#!/bin/sh
# upgrade.sh, PHASE=certs: certificates issued anew for a control-plane node
# whose address changed since its cluster was made. It serves a control plane
# made by hand with kubeadm init (the cloud GPU cluster's); one control-plane.sh
# made names its addresses. Sourced by upgrade.sh.

phase_certs() {
  M=/etc/kubernetes/manifests P=/etc/kubernetes/pki
  [ -e $M/kube-apiserver.yaml ] || { stamp "not a control-plane node: no certificates to look at"; exit 0; }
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
  lacking=$("$B/station-bootstrap" cert-sans "$WATCH/ClusterConfiguration.before.yaml" $P "${endpoint%:*}" $(echo "$client,$peer" | tr , '\n' | sed 's#^https://##; s#:[0-9]*$##') $tunnel 2>&1 > "$WATCH/ClusterConfiguration") || fail "$lacking"
  [ -z "$lacking" ] || reissue_certs
  # A member that etcd knows at another peer address than the one it is
  # started with (the address of the day the cluster was made) is one that a
  # member joining later could not reach.
  member=$(etcdctl "$node" member list | grep ", $(sed -n 's/^ *- --name=//p' $M/etcd.yaml), ")
  registered=$(echo "$member" | cut -d, -f4 | tr -d ' ')
  if [ "$registered" != "$peer" ]; then
    etcdctl "$node" member update "${member%%,*}" --peer-urls="$peer" >/dev/null
    stamp "etcd member ${member%%,*}: peer address $registered -> $peer"
  fi
  [ -n "$lacking" ] || [ "$registered" != "$peer" ] || stamp "the certificates name every address of this node: nothing to do"
}

# reissue_certs: the certificates phase_certs found lacking ($lacking) issued
# anew by kubeadm, everything kept first, and etcd and the API server restarted on them.
reissue_certs() {
  echo "$lacking" | while read -r line; do stamp "$line"; done
  dir=/var/backups/rlark-kube-upgrade/certs-$(date +%Y%m%d%H%M%S)
  install -d -m 700 "$dir" "$dir/replaced"
  # Without kubeadm's own copies of etcd from earlier upgrades.
  (umask 077 && tar -cpf "$dir/etc-kubernetes.tar" -C / --exclude=etc/kubernetes/tmp etc/kubernetes)
  etcdctl "$node" snapshot save /var/lib/etcd/rlark-snapshot-before-certs.db > "$dir/etcd-snapshot.log" 2>&1 || { tail -5 "$dir/etcd-snapshot.log" >&2; fail "etcd snapshot"; }
  mv /var/lib/etcd/rlark-snapshot-before-certs.db "$dir/etcd-snapshot.db"
  cp "$WATCH/ClusterConfiguration.before.yaml" "$dir/"
  # kubeadm would take the node's name and address from the hostname and the
  # default route; they are the ones the node has in the cluster.
  { printf 'apiVersion: %s\nkind: InitConfiguration\nlocalAPIEndpoint: {advertiseAddress: "%s", bindPort: %s}\nnodeRegistration: {name: "%s", criSocket: "unix://%s"}\n---\n' \
      "$(sed -n 's/^apiVersion: //p' "$WATCH/ClusterConfiguration")" "${endpoint%:*}" "${endpoint##*:}" "$node" "$SOCKET"; cat "$WATCH/ClusterConfiguration"; } > "$dir/kubeadm.yaml"
  # Only the certificates are taken out of the archive on the way back: the
  # kubelet makes every static pod anew whose manifest is written again.
  undo=$dir/undo.sh
  cat > "$undo" <<UNDO
#!/bin/sh
. $B/lib.sh
tar -xpf $dir/etc-kubernetes.tar -C / etc/kubernetes/pki && kill \$(port_pid ${client##*:}) \$(port_pid ${endpoint##*:})
UNDO
  stamp "kept in $dir: /etc/kubernetes (etc-kubernetes.tar), etcd (etcd-snapshot.db), the cluster's kubeadm configuration (ClusterConfiguration.before.yaml)"
  stamp "to put the old certificates back, as root on this node (the kubelet starts etcd and the API server again, the API is away for about a minute; the names stay in the kubeadm configuration): sh $undo"
  for crt in $(echo "$lacking" | cut -d' ' -f1); do
    # kubeadm keeps a certificate it finds. etcd reads its certificate from
    # the file for every connection: no failure may leave the node without it.
    mv "$P/$crt" "$P/${crt%.crt}.key" "$dir/replaced/"
    kubeadm init phase certs "$(echo "${crt%.crt}" | tr / -)" --config "$dir/kubeadm.yaml" > "$dir/kubeadm-$(basename "$crt").log" 2>&1 ||
      { tar -xpf "$dir/etc-kubernetes.tar" -C / etc/kubernetes/pki; tail -15 "$dir/kubeadm-$(basename "$crt").log" >&2; fail "kubeadm init phase certs for $crt; the old certificates are back"; }
  done
  stamp "issued anew by kubeadm $(kubeadm version -o short): $(echo "$lacking" | cut -d' ' -f1 | tr '\n' ' ')"
  # The names go into the cluster's kubeadm configuration: kubeadm issues a
  # certificate from it whenever it makes one anew.
  admin create configmap kubeadm-config --from-file="ClusterConfiguration=$WATCH/ClusterConfiguration" --dry-run=client -o yaml | admin replace -f - >/dev/null
  # A static pod's container is started again by the kubelet when its
  # process ends, at once or, one that was started not long ago, up to five
  # minutes later; etcd first, the API server does not come up without it.
  t0=$(date +%s)
  old=$(port_pid "${client##*:}"); kill "$old"
  while kill -0 "$old" 2>/dev/null; do sleep 1; done
  retry 330 1 "etcd does not answer at $client 330 s after it was stopped to load the new certificates. Back: sh $undo" \
    curl -fsS -m 2 --cacert $P/etcd/ca.crt --cert $P/etcd/healthcheck-client.crt --key $P/etcd/healthcheck-client.key "$client/health"
  stamp "etcd answers at $client, the address it advertises, $(( $(date +%s) - t0 )) s after it was stopped"
  t0=$(date +%s)
  # The API server closes its port at once and then waits a minute for
  # its watchers to leave: it is not waited for.
  old=$(port_pid "${endpoint##*:}"); kill "$old"
  sleep 3
  kill -9 "$old" 2>/dev/null || true
  retry 330 1 "the API server is not ready at $endpoint 330 s after it was stopped to load the new certificate. Back: sh $undo" \
    curl -fsS -m 2 --cacert $P/ca.crt "https://$endpoint/readyz"
  stamp "the API server is ready at $endpoint $(( $(date +%s) - t0 )) s after it was stopped"
}

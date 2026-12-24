#!/bin/sh
# control-plane.sh: what makes the control plane kubeadm left a cluster of the site: its
# manifests, its snapshots, what its Node says. Sourced by control-plane.sh.

# api_up: the API answers; a control plane made from a snapshot drops the ones it replaces.
api_up() {
  retry 150 2 "the API does not answer at https://$name:6443 after 5 min: journalctl -u kubelet" adm get --raw /readyz
  rm -rf "$HANDOVER"
  [ -e "$S/from-snapshot" ] || return 0
  # The snapshot's other control-plane nodes are none any more: etcd is this one
  # member. A machine among them that should stay in the cluster is installed as
  # a worker.
  local other
  for other in $(adm get nodes -l node-role.kubernetes.io/control-plane -o name | grep -v "^node/$NODE_NAME\$" || true); do
    adm delete "$other" --wait=false >/dev/null
    stamp "${other#node/} was the control plane this one replaces: its Node object is removed"
  done
  # kube-proxy and Calico reach the API at the name, which has another address
  # now, and their pods resolve it with the copy of /etc/hosts they were started
  # with: started again, they read the file as it is now.
  [ -e "$S/restart-network" ] || return 0
  adm -n kube-system rollout restart daemonset kube-proxy calico-node >/dev/null
  rm "$S/restart-network"
}

# calico_for_this_cluster MANIFEST: the project's manifest set to this cluster: the
# nodes find each other at their tunnel addresses, and a pod's MTU fits into the tunnel.
# The settings of calico-node go before the first one of its address pool.
calico_for_this_cluster() {
  awk -v mtu="$POD_MTU" -v interface="$TUNNEL_INTERFACE" -v pods="$POD_SUBNET" '
    function setting(name, value) { printf "%s- name: %s\n%s  value: \"%s\"\n", indent, name, indent, value }
    /^ *- name: CALICO_IPV4POOL_IPIP/ {
      indent = substr($0, 1, index($0, "-") - 1)
      setting("IP_AUTODETECTION_METHOD", "interface=" interface)
      setting("CALICO_IPV4POOL_CIDR", pods)
      setting("FELIX_IGNORELOOSERPF", "true")
    }
    { sub(/veth_mtu: "0"/, "veth_mtu: \"" mtu "\""); print }' "$1"
}

# cni_api_endpoint: calico-node and the CNI plugin reach the API at the name, as the
# kubelet and kube-proxy do. Through the Service address, a node's packets would leave
# with the source address of its default route, and robots all have the same.
cni_api_endpoint() {
  cat > "$S/manifests/00-api-endpoint.yaml" <<ENDPOINT
apiVersion: v1
kind: ConfigMap
metadata: {name: kubernetes-services-endpoint, namespace: kube-system}
data: {KUBERNETES_SERVICE_HOST: "$name", KUBERNETES_SERVICE_PORT: "6443"}
ENDPOINT
  logged "$S/apply.log" "apply the API endpoint of the CNI" adm apply -f "$S/manifests/00-api-endpoint.yaml"
}

# manifests: the cluster's own pieces, every manifest of the bundle in name order:
# Calico, then the site's. The node is Ready with them.
manifests() {
  install -d "$S/manifests"
  cni_api_endpoint
  # A manifest is applied when it is not the one this machine applied last.
  local manifest applied rendered
  for manifest in "$B"/manifests/*.yaml; do
    [ -e "$manifest" ] || continue
    applied=$S/manifests/$(basename "$manifest")
    rendered=$applied.new
    case $manifest in
    */calico.yaml) calico_for_this_cluster "$manifest" > "$rendered" ;;
    *) cp "$manifest" "$rendered" ;;
    esac
    if ! cmp -s "$rendered" "$applied"; then
      logged "$S/apply.log" "apply $(basename "$manifest")" adm apply -f "$rendered"
      mv "$rendered" "$applied"
      changed=manifests
      stamp "applied $(basename "$manifest")"
    fi
    rm -f "$rendered"
  done
  retry 150 2 "the node is not Ready after 5 min: kubectl --kubeconfig $K/admin.conf describe node $NODE_NAME" \
    node_ready adm "$NODE_NAME"
}

# write_snapshot_service SOCKET: the program (etcd-snapshot.sh, given this control plane's
# settings), the service that runs it and its timer, in the bundle's directory.
write_snapshot_service() {
  {
    cat <<SETTINGS
#!/bin/sh
# Written by control-plane.sh from etcd-snapshot.sh.
SOCKET="$1" CTR="$(ctr_of "$1")"
ETCD_SNAPSHOT_DIR="$ETCD_SNAPSHOT_DIR" ETCD_SNAPSHOT_KEEP=$ETCD_SNAPSHOT_KEEP
SETTINGS
    sed 1d "$B/etcd-snapshot.sh"
  } > "$B/rlark-etcd-snapshot"
  cat > "$B/rlark-etcd-snapshot.service" <<UNIT
[Unit]
Description=etcd snapshot of this control plane into $ETCD_SNAPSHOT_DIR
[Service]
Type=oneshot
ExecStart=/opt/rlark/bin/rlark-etcd-snapshot
UNIT
  # Persistent: a machine that was off at four takes the snapshot when it is on again.
  cat > "$B/rlark-etcd-snapshot.timer" <<UNIT
[Unit]
Description=Daily etcd snapshot of this control plane
[Timer]
OnCalendar=*-*-* 04:00:00
Persistent=true
[Install]
WantedBy=timers.target
UNIT
}
# snapshots SOCKET: a snapshot of etcd every day by the runtime at SOCKET, the first one now, and the keys a control
# plane is rebuilt from beside it (FROM_SNAPSHOT on the machine that takes this one's place).
snapshots() {
  write_snapshot_service "$1"
  local rewritten=
  if ! cmp -s "$B/rlark-etcd-snapshot" /opt/rlark/bin/rlark-etcd-snapshot; then
    install -m 755 "$B/rlark-etcd-snapshot" /opt/rlark/bin/rlark-etcd-snapshot
    rewritten=yes
  fi
  if update_units rlark-etcd-snapshot.service rlark-etcd-snapshot.timer; then rewritten=yes; fi
  if [ -z "$rewritten" ] && systemctl is-enabled rlark-etcd-snapshot.timer >/dev/null 2>&1; then return 0; fi
  systemctl daemon-reload
  systemctl enable --now rlark-etcd-snapshot.timer >/dev/null 2>&1
  systemctl start rlark-etcd-snapshot.service || fail "the first etcd snapshot: journalctl -u rlark-etcd-snapshot"
  changed=snapshots
  stamp "etcd snapshot every day at 04:00 into $ETCD_SNAPSHOT_DIR; the first: $(newest_snapshot "$ETCD_SNAPSHOT_DIR")"
}

# machine_addresses: the addresses the machine has in the network it stands in now.
machine_addresses() {
  ip -4 -o addr show |
    awk -v tunnel="$TUNNEL_INTERFACE" '$2 != tunnel && $2 !~ /^(lo|tunl0|vxlan\.calico|cali.*)$/ {print $4}' | cut -d/ -f1
}
# cluster_records: what makes this machine the cluster's control plane and names addresses:
# the kubeconfigs, the static pods, the objects of the cluster and etcd's members.
cluster_records() {
  cat $K/*.conf $K/manifests/*.yaml /var/lib/kubelet/kubeadm-flags.env
  adm -n kube-system get configmap kubeadm-config kube-proxy kubernetes-services-endpoint -o yaml
  adm -n kube-public get configmap cluster-info -o yaml
  adm get endpoints kubernetes -o yaml
  node_field '{.status.addresses}'
  etcdctl "$NODE_NAME" member list
}
# addresses: a refusal to call it done while a certificate, a kubeconfig, etcd or an
# object of the cluster holds one of them: it would tie the control plane to that network.
addresses() {
  local found records address
  found=$("$B/station-bootstrap" cert-addresses $K/pki $(machine_addresses))
  records=$(cluster_records 2>&1)
  for address in $(machine_addresses); do
    if echo "$records" | grep -q -w -F "$address"; then
      found="$found
a kubeconfig, a static pod, etcd's members or an object of the cluster holds $address"
    fi
  done
  [ -z "$found" ] ||
    fail "this control plane holds an address of the network the machine stands in, and would not survive the machine's" \
      "move to another:
$found"
}

# node_field JSONPATH: a field of this control plane's Node.
node_field() { adm get node "$NODE_NAME" -o jsonpath="$1"; }

# annotations SETTINGS SPEC: what this node was installed from and how that went (lib-own-node.sh, node_install).
annotations() {
  local installed='.metadata.annotations.rlark\.io/node-install'
  [ "$(node_field "{$installed-spec} {$installed-state}")" != "$2 ok" ] || return 0
  node_install "$1" ok
  changed=annotations
}
# rlark_label: the cluster's agent registers with the management plane the nodes that
# carry this label; a control plane is one of them. Not its category: a node class's
# addons choose their nodes by that.
rlark_label() {
  if [ "$(node_field '{.metadata.labels.rlark\.io/enabled}')" != true ]; then
    adm label node "$NODE_NAME" --overwrite rlark.io/enabled=true >/dev/null
    changed=label
  fi
}
# workloads_taint: kubeadm taints a control plane; a machine that runs its cluster's
# work has it taken off, and one that does not keeps it.
workloads_taint() {
  local tainted; tainted=$(control_plane_taint adm "$NODE_NAME")
  if [ "$WORKLOADS" = yes ] && [ -n "$tainted" ]; then
    adm taint node "$NODE_NAME" node-role.kubernetes.io/control-plane- >/dev/null
    changed=taint
  elif [ "$WORKLOADS" != yes ] && [ -z "$tainted" ]; then
    adm taint node "$NODE_NAME" node-role.kubernetes.io/control-plane:NoSchedule >/dev/null
    changed=taint
  fi
}

#!/bin/sh
# Makes this machine the control plane of a cluster; station-bootstrap runs it
# as a host process. One command, by a person with sudo, on the machine:
#
#   sudo docker run --rm --privileged --net=host --pid=host -e CONTROL_PLANE_NAME=cp.<cluster-id>.rlark.internal \
#     -e POD_SUBNET=... -e SERVICE_SUBNET=... IMAGE control-plane
#
# It asks Station API for nothing and carries no credential. Run again, it
# goes on where an earlier run stopped, and changes nothing on a machine that
# is finished. "IMAGE control-plane check" runs the pre-flight alone and
# changes nothing. "IMAGE control-plane undo" takes the control plane away
# again and puts the machine back into the cluster it had left.
#
# A cluster's control plane moves to another machine with the cluster:
#   on the machine it leaves   IMAGE control-plane handover   with SUCCESSOR=<node>: no more writes, a last snapshot,
#                                                             everything stopped; the snapshot and the cluster's keys
#                                                             are given to that node's kubelet, and to nobody else
#   on the machine it goes to  IMAGE control-plane            with FROM_CONTROL_PLANE=<the old one's tunnel address>,
#                                                             on that node, a worker of the cluster: it takes the
#                                                             snapshot and goes on from there; the site network is
#                                                             to give the name its address (SiteNetwork, names)
#   on the machine it leaves   IMAGE control-plane undo       once the nodes are Ready under the new one
# Until that undo, "IMAGE control-plane resume" on the old machine (after undo
# on the new one, and the name given back) takes up where handover stopped.
#
# In order:
#   pre-flight  every refusal, before anything is changed
#   snapshot    with FROM_CONTROL_PLANE, the wait for the old control plane to
#               be handed over: it is not stopped for a machine that refuses
#   leave       a machine that is a node of another cluster is drained there
#               with its kubelet's credentials and leaves: its pods, the
#               kubelet's state and the CNI configuration go; the container
#               runtime, its images, docker, drivers and the tunnel stay, and
#               nothing is restarted. What made it a node is kept for undo
#   tunnel      the site tunnel becomes a host service with the key and the
#               configuration the machine has (lib-tunnel.sh); the interface is not
#               taken down in between
#   kubelet     the bundle's kubelet; this machine's share for everything that
#               is not Kubernetes as a drop-in (SYSTEM_RESERVED_*)
#   name        CONTROL_PLANE_NAME resolves to the tunnel address on this
#               machine by a line of its own in /etc/hosts; every other node
#               has it from the site's names (SiteNetwork, names), which
#               must not give it another address
#   init        kubeadm init at the bundle's version: the endpoint is the
#               name; the certificates name it, the tunnel address and the
#               node; etcd listens on the tunnel address; the four components
#               get requests and limits; with FROM_SNAPSHOT, etcd holds a
#               snapshot of the control plane this one replaces, and the
#               cluster's CAs are its
#   manifests   the bundle's: Calico over the tunnel interface, reaching the
#               API at the name and not through its Service; then the site's
#   snapshots   a daily etcd snapshot into ETCD_SNAPSHOT_DIR, the first one now
#   addresses   a refusal to call it done while a certificate, a kubeconfig,
#               etcd or an object of the cluster holds an address of this
#               machine other than the tunnel's
#   annotations rlark.io/node-install-spec and -state (lib.sh)
#
# Nothing of the control plane knows the machine by an address of its own
# network: the machine can be carried to another network, and comes back as
# the same control plane when its tunnel does. The machine's swap, its docker,
# its GPU and what runs outside Kubernetes are not touched or restarted.
#
# Parameters (environment):
#   CONTROL_PLANE_NAME      required: the name every node reaches the API at
#   POD_SUBNET, SERVICE_SUBNET   required
#   NODE_NAME               this node's name (the one it has, else the hostname)
#   TUNNEL_INTERFACE        st-wg0
#   TUNNEL_ADDRESS          the address this machine was admitted with by a code (join.go), whose document is
#                           bootstrap.json: the tunnel of an earlier membership goes once the machine
#                           has left its old cluster. Without it, the
#                           machine's tunnel is the one it has
#   POD_MTU                 1360
#   WORKLOADS               yes: the machine runs its cluster's work too (a new site's first machine, its
#                           GPUs the site's): no control-plane taint, and the reservations below default to
#                           what the system needs; otherwise it runs the control plane only
#   SYSTEM_RESERVED_MEMORY  what Kubernetes may never take (Gi or Mi; all but 8 Gi, or with WORKLOADS
#                           16 Gi, an eighth of a smaller machine)
#   SYSTEM_RESERVED_CPU     likewise, in CPUs (all but 4, or with WORKLOADS 4, a quarter of a smaller machine)
#   ETCD_SNAPSHOT_DIR       /var/backups/rlark-etcd; ETCD_SNAPSHOT_KEEP 14
#   NODE_VOLUMES            the machine's volumes, "NAME=SIZE:PATH,..." (lib-volumes.sh), made before its runtime
#   FROM_CONTROL_PLANE      the tunnel address of the control plane that was
#                           handed over to this node: its snapshot is taken from it
#   FROM_SNAPSHOT           a directory written by another control plane's
#                           snapshot service (etcd-*.db and pki.tar): this
#                           machine takes that control plane's place
# What it replaces or removes is kept under /var/backups/rlark-control-plane.
set -eu
. /var/lib/rlark/bootstrap/lib.sh
. "$B/lib-tunnel.sh"
. "$B/lib-runtime.sh"
. "$B/lib-volumes.sh"
. "$B/lib-kubelet.sh"
. "$B/control-plane-preflight.sh"
export PATH="/opt/rlark/bin:$PATH"
S=/var/lib/rlark/control-plane K=/etc/kubernetes
# Where the snapshot of the control plane handed over to this node is put.
HANDOVER=/var/lib/rlark/control-plane-handover
OLD=$S/old-cluster
changed=
: "${WORKLOADS:=no}" "${TUNNEL_INTERFACE:=st-wg0}" "${POD_MTU:=1360}"
: "${ETCD_SNAPSHOT_DIR:=/var/backups/rlark-etcd}" "${ETCD_SNAPSHOT_KEEP:=14}"
name=${CONTROL_PLANE_NAME:-}
VERSION=$("$B/bin/kubeadm" version -o short)
adm() { kubectl --kubeconfig $K/admin.conf "$@"; }
# The cluster the machine is a node of, asked as its kubelet.
old() { "$B/bin/kubectl" --kubeconfig $K/kubelet.conf "$@"; }
initialized() { [ -e "$S/initialized" ]; }
node=$(node_name)
NODE_NAME=${NODE_NAME:-$node}
kubelet=$(systemctl show kubelet -p ExecStart --value 2>/dev/null | sed -n 's/.*path=\([^ ;]*kubelet\) .*/\1/p')
# What the control plane was made with: running this again does not change it.
made_with() { echo "name=$name pods=$POD_SUBNET services=$SERVICE_SUBNET address=$ADDRESS node=$NODE_NAME"; }
# The newest snapshot of a control plane's snapshot service in DIR.
newest_snapshot() { ls -1t "$1"/etcd-*.db 2>/dev/null | head -1; }
# cpu request, cpu limit, memory request and limit (Mi) of the four static
# pods: enough for a site of a hundred nodes, and no more than a workstation
# can give beside its desktop. The API server's watch caches grow when a whole
# site changes hands at once (every Node deleted and made again).
RESOURCES='kube-apiserver 250m 2 1024 6144
etcd 100m 1 384 1536
kube-controller-manager 100m 1 192 1024
kube-scheduler 50m 500m 96 512'

# tunnel_address: this machine's address in the site tunnel: the one a code admitted
# it with, else the interface's, or the one its document gives it.
tunnel_address() {
  [ -z "${TUNNEL_ADDRESS:-}" ] || { echo "$TUNNEL_ADDRESS"; return; }
  tunnel_ip | grep . && return 0
  for document in /var/lib/station/wg/last-applied.json /etc/rlark/station/bootstrap.json; do
    # The machine's own is the one with a prefix length; the names' have none.
    [ -s "$document" ] || continue
    tr -d ' \t\n' < "$document" | grep -o '"address":"[0-9.]*/' | head -1 | cut -d'"' -f4 | cut -d/ -f1 | grep . && return 0
  done
}
# tunnel_document: the document the machine's tunnel runs on: the one of the code that
# admitted it, else the first there is (station-gateway's order).
tunnel_document() {
  [ -z "${TUNNEL_ADDRESS:-}" ] || { echo /etc/rlark/station/bootstrap.json; return; }
  for document in /run/station-network/config.json /var/lib/station/wg/last-applied.json /etc/rlark/station/bootstrap.json; do
    [ ! -s "$document" ] || { echo "$document"; return; }
  done
}
# named_elsewhere: what the site network gives this control plane's name, if it is
# not this machine's address. The other nodes find the control plane by it: the
# name may be missing there still, not be elsewhere.
named_elsewhere() {
  tr -d ' \t\n' < "$(tunnel_document)" | grep -o '"names":\[[^]]*\]' |
    grep -o "{\"name\":\"$name\",\"address\":\"[0-9.]*\"}" |
    grep -v -F "\"$(tunnel_address | head -1)\"" || true
}
# same_cluster: this machine is a node of the very cluster whose control
# plane it takes over: the snapshot's CA is the one it trusts. Before there is a
# snapshot, FROM_CONTROL_PLANE says so: a control plane that hands over gives
# its snapshot to a node of its own only.
same_cluster() {
  [ -n "${FROM_SNAPSHOT:-}" ] || { [ -n "${FROM_CONTROL_PLANE:-}" ]; return; }
  [ -e $K/pki/ca.crt ] && tar -xOf "$FROM_SNAPSHOT/pki.tar" pki/ca.crt 2>/dev/null | cmp -s - $K/pki/ca.crt
}
# --- snapshot: the control plane that was handed over to this node gives it its
# last snapshot and the cluster's keys, for this node's kubelet certificate. It
# may be asked before it is handed over: this waits (move-control-plane.sh hands
# it over once the pre-flight has passed here).
handed_over_snapshot() {
  { [ -n "${FROM_CONTROL_PLANE:-}" ] && ! initialized; } || return 0
  FROM_SNAPSHOT=$HANDOVER
  fetched() {
    [ -e $HANDOVER/pki.tar ] ||
      "$B/station-bootstrap" snapshot-fetch "$FROM_CONTROL_PLANE:6444" "$name" $HANDOVER 2> "$B/handover.log"
  }
  wait_for 120 5 fetched ||
    fail "the control plane at $FROM_CONTROL_PLANE has not given this node its snapshot after 10 min ($(tail -1 "$B/handover.log")): it does once it is handed over to this node (control-plane handover with SUCCESSOR=$node)"
  snapshot=$(newest_snapshot "$FROM_SNAPSHOT")
}

# drain_from_old_cluster: the node cordoned, and its pods asked to go. A kubelet
# may evict the pods of its own node. DaemonSet and static pods end with the node;
# a pod that will not leave in two minutes does too.
drain_from_old_cluster() {
  old cordon "$node" >/dev/null
  old_pods | while read -r namespace pod kind; do
    old create --raw "/api/v1/namespaces/$namespace/pods/$pod/eviction" -f - >/dev/null 2>&1 <<EVICTION || true
{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":"$pod","namespace":"$namespace"}}
EVICTION
  done
  drained() { [ -z "$(old_pods)" ]; }
  wait_for 60 2 drained || true
  stamp "$node is cordoned and drained in its cluster; $(old_pods | grep -c . || true) pods would not leave"
}
old_pods() {
  old get pods -A --field-selector "spec.nodeName=$node" \
    -o jsonpath='{range .items[*]}{.metadata.namespace} {.metadata.name} {.metadata.ownerReferences[0].kind}{"\n"}{end}' |
    grep -v -E ' (DaemonSet|Node)$' || true
}

# --- leave: a node of another cluster is drained there and leaves it. This
# serves a machine that is a worker of one cluster and becomes the control plane
# of another (a workstation of the office cluster taking a robot cluster's), and
# the takeover of its own cluster's control plane (same_cluster).
leave() {
  { [ -e $K/kubelet.conf ] && [ ! -e "$S/init-started" ]; } || [ -e "$S/leaving" ] || return 0
  if [ ! -e "$S/leaving" ]; then
    echo "$SOCKET" > "$S/socket"
    dirname "$kubelet" > "$S/old-bin"
    if same_cluster; then
      # That control plane is handed over and answers nobody, and the node and
      # its pods are in the snapshot. What is this node's own in its kubelet
      # configuration is in its drop-ins, which stay.
      : > "$S/kubelet-overrides.yaml"
      keep_old_cluster
      touch "$S/took-over"
    else
      # What this node's kubelet configuration has that its cluster's does not
      # (swap handling, a CPU policy) is the machine's own and goes along.
      old -n kube-system get configmap kubelet-config -o jsonpath='{.data.kubelet}' > "$S/old-cluster-kubelet.yaml"
      "$B/station-bootstrap" kubelet-overrides /var/lib/kubelet/config.yaml "$S/old-cluster-kubelet.yaml" > "$S/kubelet-overrides.yaml"
      drain_from_old_cluster
      keep_old_cluster
    fi
    touch "$S/leaving"
  fi
  kubeadm=$(cat "$S/old-bin")/kubeadm
  [ -x "$kubeadm" ] || kubeadm=$B/bin/kubeadm
  kube_reset "$kubeadm" "$SOCKET" "$S/reset.log"
  date > "$S/left"
  rm -f "$S/leaving"
  changed=left
  if [ -e "$S/took-over" ]; then
    stamp "no longer a worker of its cluster, whose control plane it takes over; runtime $SOCKET and its images are kept"
    return 0
  fi
  stamp "left the old cluster; runtime $SOCKET and its images are kept. Its Node object $node stays there, cordoned, until an administrator of that cluster removes it (kubectl delete node $node); undo needs it gone only if the name is given to another machine"
}

# --- the bundle's programs and the tunnel, a host service (lib-tunnel.sh)
install_tunnel() {
  install -d /opt/rlark/bin /opt/cni/bin
  for binary in "$B"/bin/*; do
    cmp -s "$binary" "/opt/rlark/bin/$(basename "$binary")" || { install -m 755 "$binary" /opt/rlark/bin/; changed=binaries; }
  done
  [ ! -d "$B/cni" ] || cp -n "$B"/cni/* /opt/cni/bin/
  # Admitted by a code: what an earlier membership computed is older than the code's
  # document, and would be preferred to it. It goes here, as in install.sh: until the
  # machine has left its old cluster, it reaches it over that tunnel.
  if [ -n "${TUNNEL_ADDRESS:-}" ]; then
    rm -f /run/station-network/config.json /var/lib/station/wg/last-applied.json
    tunnel_of_before "$TUNNEL_ADDRESS"
  fi
  tunnel_service
  "$B/bin/station-gateway" --config "$(tunnel_document)" --await-peers ||
    fail "no peer of the site tunnel that this machine dials has answered it: no node would reach a control plane here. station-gateway --config $(tunnel_document) --status"
  [ "$(tunnel_ip)" = "$ADDRESS" ] || fail "the tunnel service is running, but $TUNNEL_INTERFACE does not hold $ADDRESS: journalctl -u rlark-station-gateway"
}

# --- the runtime the machine has, or one of its own, with the bundle's images
install_runtime() {
  kernel
  volumes
  [ -e "$S/socket" ] || { own_runtime; echo "$SOCKET" > "$S/socket"; }
  registry
  [ "$(cat "$S/images" 2>/dev/null)" != "$(cat "$B/tag")" ] || return 0
  import_images "$B/images"
  import_images "$B/images/control-plane"
  cat "$B/tag" > "$S/images"
  changed=images
  stamp "tunnel up ($ADDRESS on $TUNNEL_INTERFACE, a host service); the images of $VERSION are in the runtime at $SOCKET"
}

# --- the bundle's kubelet, and what it leaves to the system
install_kubelet() {
  changed_before=$changed changed=
  kubelet_unit
  preflight=$(cgroup_v1)
  cat > "$B/20-rlark-control-plane.conf" <<CONF
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
systemReserved:
  cpu: "$SYSTEM_RESERVED_CPU"
  memory: $SYSTEM_RESERVED_MEMORY
CONF
  if update_file "$B/20-rlark-control-plane.conf" $K/kubelet.conf.d/20-rlark-control-plane.conf; then changed=reservation; fi
  # A kubelet that is running reads its unit and its drop-ins when it starts.
  if [ -n "$changed" ] && initialized; then systemctl restart kubelet; fi
  changed=${changed:-$changed_before}
}

# --- the control plane's name, which this machine resolves by a line of its own.
# (That line is the first; the site's line below it may still say the machine the
# control plane was handed over from.)
name_this_machine() {
  hosts_name "$ADDRESS" "$name"
  resolves_here() { [ "$(getent hosts "$name" | awk 'NR == 1 {print $1}')" = "$ADDRESS" ]; }
  wait_for 30 1 resolves_here ||
    fail "$name does not resolve to $ADDRESS on this machine ($(getent hosts "$name" || echo "not at all")): /etc/hosts, journalctl -u rlark-station-gateway"
}

# kubeadm_config: kubeadm's configuration and patches (the components' resources,
# this node's own kubelet settings). The node is reached at the name and its
# tunnel address only: an address of the machine's own network in a certificate
# or in etcd's URLs would tie the control plane to that network.
kubeadm_config() {
  rm -rf "$S/patches" && install -d "$S/patches"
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
  [ ! -s "$S/kubelet-overrides.yaml" ] || cp "$S/kubelet-overrides.yaml" "$S/patches/kubeletconfiguration+merge.yaml"
  cat > "$S/kubeadm.yaml" <<KUBEADM
apiVersion: kubeadm.k8s.io/v1beta4
kind: InitConfiguration
localAPIEndpoint: {advertiseAddress: "$ADDRESS", bindPort: 6443}
nodeRegistration:
  name: "$NODE_NAME"
  criSocket: unix://$SOCKET
  ignorePreflightErrors: [Swap, FileExisting-conntrack, FileExisting-socat${FROM_SNAPSHOT:+, DirAvailable--var-lib-etcd}${preflight:+, $preflight}]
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

# take_over_snapshot: the cluster's own CAs and service-account keys: every node's
# kubelet and every token go on being valid. The certificates are issued anew by
# kubeadm, for this machine. etcd becomes a cluster of this one member.
take_over_snapshot() {
  install -d $K
  tar -xpf "$FROM_SNAPSHOT/pki.tar" -C $K
  rm -rf /var/lib/etcd
  logged "$S/etcd-restore.log" "etcd restore from $snapshot" \
    etcd_restore "$(kubeadm config images list --kubernetes-version "$VERSION" 2>/dev/null | grep '/etcd:')" \
    "$snapshot" "$NODE_NAME" "$NODE_NAME=https://$ADDRESS:2380" "https://$ADDRESS:2380"
  basename "$snapshot" > "$S/from-snapshot"
  touch "$S/restart-network"
  stamp "etcd holds $(basename "$snapshot") of $FROM_SNAPSHOT"
}

# --- kubeadm_init
kubeadm_init() {
  initialized && return 0
  if [ -e "$S/init-started" ]; then
    stamp "an earlier run stopped inside kubeadm init: starting it over"
    kube_reset kubeadm "$SOCKET" "$S/reset.log"
  fi
  kubeadm_config
  touch "$S/init-started"
  [ -z "${FROM_SNAPSHOT:-}" ] || take_over_snapshot
  logged "$S/init.log" "kubeadm init; its log is $S/init.log. Run the same command again to start it over, or with undo to go back" \
    kubeadm init --config "$S/kubeadm.yaml"
  # Nodes join with a token Station API makes for each of them; none is left standing.
  for token in $(kubeadm token list -o jsonpath='{.token}{"\t"}{.description}{"\n"}' | grep "generated by 'kubeadm init'" | cut -f1); do
    kubeadm token delete "$token" >/dev/null
  done
  made_with > "$S/cluster"
  date > "$S/initialized"
  changed=init
  stamp "kubeadm init done: the API answers at https://$name:6443"
}

# The API answers; a control plane made from a snapshot drops the ones it replaces.
api_up() {
  retry 150 2 "the API does not answer at https://$name:6443 after 5 min: journalctl -u kubelet" adm get --raw /readyz
  rm -rf "$HANDOVER"
  [ -e "$S/from-snapshot" ] || return 0
  # The snapshot's other control-plane nodes are none any more: etcd is this one
  # member. A machine among them that should stay in the cluster is installed as
  # a worker.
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
calico_for_this_cluster() {
  sed -e "s#veth_mtu: \"0\"#veth_mtu: \"$POD_MTU\"#" \
    -e "s#^\( *\)- name: CALICO_IPV4POOL_IPIP#\
\1- name: IP_AUTODETECTION_METHOD\n\1  value: \"interface=$TUNNEL_INTERFACE\"\n\
\1- name: CALICO_IPV4POOL_CIDR\n\1  value: \"$POD_SUBNET\"\n\
\1- name: FELIX_IGNORELOOSERPF\n\1  value: \"true\"\n&#" "$1"
}

# --- the cluster's own pieces: every manifest of the bundle, in name order.
manifests() {
  install -d "$S/manifests"
  # calico-node and the CNI plugin reach the API at the name, as the kubelet
  # and kube-proxy do. Through the Service address, a node's packets would leave
  # with the source address of its default route, and robots all have the same.
  cat > "$S/manifests/00-api-endpoint.yaml" <<ENDPOINT
apiVersion: v1
kind: ConfigMap
metadata: {name: kubernetes-services-endpoint, namespace: kube-system}
data: {KUBERNETES_SERVICE_HOST: "$name", KUBERNETES_SERVICE_PORT: "6443"}
ENDPOINT
  logged "$S/apply.log" "apply the API endpoint of the CNI" adm apply -f "$S/manifests/00-api-endpoint.yaml"
  # A manifest is applied when it is not the one this machine applied last.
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
  node_ready() { [ "$(node_field '{.status.conditions[?(@.type=="Ready")].status}')" = True ]; }
  retry 150 2 "the node is not Ready after 5 min: kubectl --kubeconfig $K/admin.conf describe node $NODE_NAME" node_ready
}

# --- a snapshot of etcd every day, and the keys a control plane is rebuilt
# from beside it (FROM_SNAPSHOT on the machine that takes this one's place).
# The service runs etcd-snapshot.sh, given this control plane's settings.
snapshots() {
  {
    cat <<SETTINGS
#!/bin/sh
# Written by control-plane.sh from etcd-snapshot.sh.
SOCKET="$SOCKET" CTR="$(ctr_of "$SOCKET")"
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
  rewritten=
  if ! cmp -s "$B/rlark-etcd-snapshot" /opt/rlark/bin/rlark-etcd-snapshot; then
    install -m 755 "$B/rlark-etcd-snapshot" /opt/rlark/bin/rlark-etcd-snapshot
    rewritten=yes
  fi
  for unit in rlark-etcd-snapshot.service rlark-etcd-snapshot.timer; do
    if update_file "$B/$unit" "/etc/systemd/system/$unit"; then rewritten=yes; fi
  done
  if [ -z "$rewritten" ] && systemctl is-enabled rlark-etcd-snapshot.timer >/dev/null 2>&1; then return 0; fi
  systemctl daemon-reload
  systemctl enable --now rlark-etcd-snapshot.timer >/dev/null 2>&1
  systemctl start rlark-etcd-snapshot.service || fail "the first etcd snapshot: journalctl -u rlark-etcd-snapshot"
  changed=snapshots
  stamp "etcd snapshot every day at 04:00 into $ETCD_SNAPSHOT_DIR; the first: $(newest_snapshot "$ETCD_SNAPSHOT_DIR")"
}

# --- addresses: what would tie this control plane to the network the machine
# stands in now, the addresses it has there (machine_addresses).
machine_addresses() {
  ip -4 -o addr show |
    awk -v tunnel="$TUNNEL_INTERFACE" '$2 != tunnel && $2 !~ /^(lo|tunl0|vxlan\.calico|cali.*)$/ {print $4}' | cut -d/ -f1
}
addresses() {
  held=$("$B/station-bootstrap" cert-addresses $K/pki $(machine_addresses))
  objects=$( { cat $K/*.conf $K/manifests/*.yaml /var/lib/kubelet/kubeadm-flags.env
    adm -n kube-system get configmap kubeadm-config kube-proxy kubernetes-services-endpoint -o yaml
    adm -n kube-public get configmap cluster-info -o yaml
    adm get endpoints kubernetes -o yaml
    node_field '{.status.addresses}'
    etcdctl "$NODE_NAME" member list; } 2>&1)
  for address in $(machine_addresses); do
    ! echo "$objects" | grep -q -w -F "$address" || held="$held
a kubeconfig, a static pod, etcd's members or an object of the cluster holds $address"
  done
  [ -z "$held" ] || fail "this control plane holds an address of the network the machine stands in, and would not survive the machine's move to another:
$held"
}

# node_field JSONPATH: a field of this control plane's Node.
node_field() { adm get node "$NODE_NAME" -o jsonpath="$1"; }
# --- annotations, the rlark.io/enabled label and the control-plane taint
annotations() {
  SETTINGS="control-plane name=$name pods=$POD_SUBNET services=$SERVICE_SUBNET interface=$TUNNEL_INTERFACE mtu=$POD_MTU reserved=$SYSTEM_RESERVED_CPU/$SYSTEM_RESERVED_MEMORY workloads=$WORKLOADS snapshots=$ETCD_SNAPSHOT_DIR/$ETCD_SNAPSHOT_KEEP"
  spec=$(cat "$B/tag").$(printf '%s' "$SETTINGS" | sha256sum | cut -c1-12)
  if [ "$(node_field '{.metadata.annotations.rlark\.io/node-install-spec} {.metadata.annotations.rlark\.io/node-install-state}')" != "$spec ok" ]; then
    node_install "$SETTINGS" ok
    changed=annotations
  fi
  # The cluster's agent registers with the management plane the nodes that
  # carry this label; a control plane is one of them. Not its category: a
  # node class's addons choose their nodes by that.
  if [ "$(node_field '{.metadata.labels.rlark\.io/enabled}')" != true ]; then
    adm label node "$NODE_NAME" --overwrite rlark.io/enabled=true >/dev/null
    changed=label
  fi
  # kubeadm taints a control plane; a machine that runs its cluster's work has it taken off, and one that does not keeps it.
  tainted=$(node_field '{.spec.taints[?(@.key=="node-role.kubernetes.io/control-plane")].effect}')
  if [ "$WORKLOADS" = yes ] && [ -n "$tainted" ]; then
    adm taint node "$NODE_NAME" node-role.kubernetes.io/control-plane- >/dev/null
    changed=taint
  elif [ "$WORKLOADS" != yes ] && [ -z "$tainted" ]; then
    adm taint node "$NODE_NAME" node-role.kubernetes.io/control-plane:NoSchedule >/dev/null
    changed=taint
  fi
}

case ${1:-} in
""|check) ;;
undo|handover|resume) . "$B/control-plane-lifecycle.sh"; "$1"; exit 0 ;;
*) fail "the arguments are check, undo, handover and resume" ;;
esac
preflight_settings
preflight_tunnel
preflight_resources
preflight_machine
preflight_passed
if [ "${1:-}" = check ]; then checked_only; exit 0; fi
handed_over_snapshot
install -d "$S" "$ETCD_SNAPSHOT_DIR"
echo "$name" > "$S/name"
echo "$ETCD_SNAPSHOT_DIR" > "$S/snapshot-dir"
leave
install_tunnel
install_runtime
install_kubelet
name_this_machine
kubeadm_init
api_up
manifests
snapshots
addresses
annotations
rm -rf "$B/images"
if [ -z "$changed" ]; then
  echo "Nothing to do: this machine is the control plane at https://$name:6443 (Kubernetes $VERSION, node $NODE_NAME, installed from $spec). Nothing was changed."
else
  echo "Done: this machine is the control plane at https://$name:6443 (node $NODE_NAME, installed from $spec)."
  echo "A node joins at $name:6443 (NodeAdmission, apiServer) and resolves the name to $ADDRESS by its site's names (SiteNetwork, names)."
fi

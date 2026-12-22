# The clusters of the run and what is tried on them. Sourced by control-plane.sh.

# up: the office cluster. Its control plane is made by the mode on a machine
# that has only a tunnel; ws joins it with the worker mode, then its tunnel is
# given to a pod (the gateway container of station-agent.yaml, its document
# from a ConfigMap instead of an agent), which is how the workstation's is run.
up() {
  down; stub
  machine office; first_tunnel office
  run_cp office CONTROL_PLANE_NAME=$OFFICE POD_SUBNET=10.244.0.0/16 SERVICE_SUBNET=10.96.0.0/16 ETCD_SNAPSHOT_DIR=/mnt/site/etcd-office
  machine ws
  worker ws office $OFFICE:6443
  on ws sh -c "ctr -n k8s.io -a /run/containerd-fleet/containerd.sock images import -" < <(docker save "$GATEWAY_IMAGE")
  k office create namespace station-system
  tunnels
  k office apply -f - <<DS
apiVersion: apps/v1
kind: DaemonSet
metadata: {name: station-agent-network, namespace: station-system}
spec:
  selector: {matchLabels: {app: station-agent-network}}
  template:
    metadata: {labels: {app: station-agent-network}}
    spec:
      hostNetwork: true
      nodeSelector: {station.rlark.io/network: enabled}
      tolerations: [{operator: Exists}]
      containers:
      - name: wireguard
        image: $GATEWAY_IMAGE
        imagePullPolicy: IfNotPresent
        env:
        - {name: NODE_NAME, valueFrom: {fieldRef: {fieldPath: spec.nodeName}}}
        - {name: STATION_GATEWAY_COMPUTED_CONFIG, value: "/documents/\$(NODE_NAME).json"}
        - {name: STATION_GATEWAY_PRUNE_ROUTES, value: "true"}
        - {name: STATION_GATEWAY_HOSTS_FILE, value: /host/etc/hosts}
        securityContext: {runAsUser: 0, capabilities: {drop: [ALL], add: [NET_ADMIN]}}
        volumeMounts:
        - {name: key, mountPath: /var/lib/station/wg}
        - {name: documents, mountPath: /documents}
        - {name: hosts, mountPath: /host/etc/hosts}
      volumes:
      - {name: hosts, hostPath: {path: /etc/hosts, type: File}}
      - {name: key, hostPath: {path: /var/lib/station/wg, type: DirectoryOrCreate}}
      - {name: documents, configMap: {name: tunnel-documents}}
DS
  on ws systemctl disable --now rlark-station-gateway
  k office label node ws --overwrite station.rlark.io/network=enabled
  k office -n station-system rollout status ds/station-agent-network --timeout=120s
  until on ws test -s /var/lib/station/wg/last-applied.json; do sleep 1; done
  workstation
}

# workstation: what makes ws the workstation: what runs on it outside
# Kubernetes (a process of a systemd unit, and a container of the machine's
# own containerd, where a workstation has docker), a kubelet setting of this
# node only, and pods of the office cluster that must go elsewhere when it leaves.
workstation() {
  on ws systemd-run --unit desktop-process --quiet sleep infinity
  on ws sh -c "ctr -n desktop images import - >/dev/null" < <(docker save --platform linux/amd64 busybox:1.36)
  on ws ctr -n desktop run -d --net-host docker.io/library/busybox:1.36 desktop sleep 1000000
  # A setting of this node only, as a workstation's swap handling is.
  on ws sh -c "sed -i '/^maxPods:/d' /var/lib/kubelet/config.yaml &&
    echo 'maxPods: 77' >> /var/lib/kubelet/config.yaml && systemctl restart kubelet"
  until [[ $(k office get node ws -o jsonpath='{.status.capacity.pods}') == 77 ]]; do sleep 1; done
  # Something of the office cluster that runs on ws and has to go elsewhere when ws leaves.
  k office create deployment guest --image="$(cat "$D/images/pause.ref")" --replicas=2
  k office patch deployment guest --type=merge -p '{"spec":{"template":{"spec":{"tolerations":[{"operator":"Exists"}]}}}}'
  k office rollout status deployment guest --timeout=120s
  k office get nodes -o wide
  k office get pods -A -o wide | grep -v kube-system
}

# witness: what must be the same before and after on the workstation.
witness() {
  local node=${1:-ws}
  on "$node" sh -c 'echo "process: pid $(systemctl show desktop-process -p MainPID --value) started $(systemctl show desktop-process -p ActiveEnterTimestamp --value)"
    echo "container: pid $(ctr -n desktop task ls | awk "/desktop/ {print \$2, \$3}") started $(ps -o lstart= -p $(ctr -n desktop task ls | awk "/desktop/ {print \$2}"))"
    echo "machine containerd: pid $(systemctl show containerd -p MainPID --value) started $(systemctl show containerd -p ActiveEnterTimestamp --value)"
    echo "tunnel: $(ip -4 -o addr show dev st-wg0 | awk "{print \$4}") ifindex $(cat /sys/class/net/st-wg0/ifindex) $(cat /var/lib/station/wg/private.key | sha256sum | cut -c1-12)"'
}

# probe FROM ADDRESS PORT SECONDS: one TCP connection a second through the
# tunnel; prints how many did not get an answer (refused is an answer).
probe() {
  on "$1" bash -c "lost=0; for i in \$(seq $4); do timeout 1 bash -c 'echo > /dev/tcp/$2/$3' 2>&1 | grep -q -v refused && lost=\$((lost+1)); sleep 1; done; echo \"tunnel probe $1 -> $2: \$lost of $4 lost\""
}

# robots [CONTROL_PLANE]: robot1 and robot2, robots' computers on the network,
# join the robot cluster as workers with the installer.
robots() {
  local cp=${1:-ws} node
  for node in robot1 robot2; do
    machine "$node"; robot_shape "$node"
    LABELS=rlark.io/node-category=robot,rlark.io/robot-id=$node TAINTS=rlark.io/node-category=robot:NoSchedule worker "$node" "$cp" "$ROBOT:6443"
  done
  k "$cp" wait --for=condition=Ready node --all --timeout=180s
  k "$cp" get nodes -o wide
}

# move NODE [FROM [TO [API]]]: a robot leaves the cluster whose control plane is
# FROM (ws) for the one of TO (office): the Job of migrate-node.sh, in its
# cluster, runs the installer on the node. BREAK=yes gives it a join token that
# is none: the join fails and the node must be back in its cluster by itself.
move() {
  local node=$1 from=${2:-ws} to=${3:-office} api=${4:-$OFFICE:6443} code t0
  import_images "$node" < "$D/installer.tar"
  code=$(LABELS=rlark.io/node-category=robot,rlark.io/robot-id=$node TAINTS=rlark.io/node-category=robot:NoSchedule \
    BAD_TOKEN=${BREAK:+abcdef.0123456789abcdef} admit "$node" "$to" "$api")
  k "$from" -n kube-system delete job "node-migrate-$node" --ignore-not-found >/dev/null
  on "$node" sh -c 'rm -f /var/lib/rlark/bootstrap/install.log'
  t0=$(now)
  from_cluster() { k "$from" "$@"; }
  IMAGE=$INSTALLER node_job from_cluster "node-migrate-$node" "$node" rlark-node-migrate migrate <<ENV
- {name: RLARK_SERVER, value: "https://$P-station-api:18443"}
- {name: RLARK_CODE, value: "$code"}
- {name: RLARK_MIGRATE, value: "node"}
- name: RLARK_CA
  value: |
$(sed 's/^/    /' "$D/pki/ca.crt")
ENV
  stamp "$node: the move is running on the node"
  until on "$node" sh -c '! systemctl is-active -q rlark-node-migrate && grep -q -E "^Done|old kubelet is started" /var/lib/rlark/bootstrap/install.log' 2>/dev/null; do sleep 2; done
  on "$node" cat /var/lib/rlark/bootstrap/install.log | sed 's/^/    /'
  stamp "$node: the installer ended $(since "$t0") after the Job was made"
}

# refusals NODE: what the mode says no to before it changes anything; the
# machine's files are the same before and after.
refusals() {
  local node=$1 before
  machine_files() {
    on "$node" sh -c 'cat /etc/hosts /etc/kubernetes/kubelet.conf 2>/dev/null | sha256sum
      ls /var/lib/rlark/control-plane 2>&1 | sha256sum
      systemctl show kubelet -p ActiveEnterTimestamp --value'
  }
  before=$(machine_files)
  refusal() { # what, then the parameters
    local what=$1 out; shift
    if out=$(run_cp "$node" "$@" 2>&1); then echo "NOT REFUSED ($what): $out"; return 1; fi
    echo "refused ($what): $(echo "$out" | grep FAILED | cut -c1-260)"
  }
  refusal "the name is an address" CONTROL_PLANE_NAME=${TUN[$node]} "${ROBOT_SUBNETS[@]}"
  refusal "no name" "${ROBOT_SUBNETS[@]}"
  refusal "a name the site network gives another machine" CONTROL_PLANE_NAME=$OFFICE "${ROBOT_SUBNETS[@]}"
  refusal "a pod network in use on the machine's networks" CONTROL_PLANE_NAME=$ROBOT POD_SUBNET=172.18.0.0/16 SERVICE_SUBNET=10.243.0.0/16
  refusal "more reserved than the machine has" CONTROL_PLANE_NAME=$ROBOT "${ROBOT_SUBNETS[@]}" SYSTEM_RESERVED_MEMORY=4096Gi
  on "$node" sh -c 'nohup sh -c "exec -a port-holder sleep 600" >/dev/null 2>&1 &
    python3 -c "import socket,time; s=socket.socket(); s.bind((\"0.0.0.0\",2379)); s.listen(); time.sleep(60)" >/dev/null 2>&1 &'
  sleep 1
  refusal "etcd's port in use" CONTROL_PLANE_NAME=$ROBOT "${ROBOT_SUBNETS[@]}"
  on "$node" pkill -f "s.bind" || true
  [[ $before == "$(machine_files)" ]] &&
    echo "nothing was changed by the refused runs"
}

# addresses NODE: where an address of the machine's own network is written
# in what makes it a control plane; nothing may be printed. The certificates'
# fingerprints are printed for a comparison across a move.
addresses() {
  local node=$1
  on "$node" sh -c '
    for address in $(ip -4 -o addr show | awk "\$2 != \"lo\" && \$2 != \"st-wg0\" && \$2 != \"tunl0\" && \$2 !~ /^cali/ {print \$4}" | cut -d/ -f1); do
      grep -r -l -w -F "$address" /etc/kubernetes /var/lib/kubelet/kubeadm-flags.env /var/lib/kubelet/config.yaml 2>/dev/null | sed "s/^/HOLDS $address: /"
      for c in /etc/kubernetes/pki/*.crt /etc/kubernetes/pki/etcd/*.crt; do openssl x509 -in $c -noout -ext subjectAltName 2>/dev/null | grep -q -w -F "$address" && echo "HOLDS $address: $c"; done
    done
    for c in apiserver etcd/server etcd/peer; do echo "$c: $(openssl x509 -in /etc/kubernetes/pki/$c.crt -noout -ext subjectAltName | tail -1 | tr -s " ")"; done
    for c in /etc/kubernetes/pki/*.crt /etc/kubernetes/pki/etcd/*.crt; do echo "$(openssl x509 -in $c -noout -fingerprint -sha256 | cut -d= -f2 | cut -c1-23) $c"; done
    grep -h "server:" /etc/kubernetes/*.conf | sort | uniq -c
    grep -h -E "advertise|listen-(client|peer)|initial-cluster=" /etc/kubernetes/manifests/etcd.yaml /etc/kubernetes/manifests/kube-apiserver.yaml'
  on "$node" sh -c '. /var/lib/rlark/bootstrap/lib.sh; PATH=/opt/rlark/bin:$PATH etcdctl "$1" member list' - "$node"
  k "$node" get endpoints kubernetes -o jsonpath='{"kubernetes endpoints: "}{.subsets[*].addresses[*].ip}{"\n"}'
  k "$node" -n kube-system get configmap kubernetes-services-endpoint -o jsonpath='{"calico reaches the API at: "}{.data.KUBERNETES_SERVICE_HOST}:{.data.KUBERNETES_SERVICE_PORT}{"\n"}'
  k "$node" get nodes -o wide
}

# relocate: the workstation is carried to another network: it gets another
# address there and boots; the site network learns its new endpoint
# (SiteNetwork, endpoints), which is all that anyone is told. Its tunnel
# address is the one it had.
relocate() {
  local t0; t0=$(now)
  # The node image's own start-up script rewrites Kubernetes' files and deletes
  # the API server's certificate when the container's address has changed; a
  # machine has no such script, so it is told that nothing changed.
  on ws sh -c "printf %s '${IP[ws-moved]}' > /kind/old-ipv4; printf %s '::ffff:${IP[ws-moved]}' > /kind/old-ipv6"
  docker stop "$P-ws" >/dev/null
  docker network disconnect kind "$P-ws"
  docker network connect --ip "${IP[ws-moved]}" kind "$P-ws"
  sed -i "s/^${IP[ws]} /${IP[ws-moved]} /" "$D/hosts-ws"
  IP[ws]=${IP[ws-moved]}; echo "${IP[ws]}" > "$D/ip-ws"
  docker start "$P-ws" >/dev/null
  until on ws systemctl is-active rlark-station-gateway >/dev/null 2>&1; do sleep 0.5; done
  tunnels
  until k ws get --raw /readyz >/dev/null 2>&1; do sleep 1; done
  stamp "ws is at ${IP[ws]} now; its API answered $(since "$t0") after the machine was switched off"
  k ws wait --for=condition=Ready node --all --timeout=300s
  stamp "every node Ready $(since "$t0") after the machine was switched off"
}

# reboot NODE: the whole machine restarts; printed is when its calico-node
# and the node were Ready again, by themselves.
reboot() {
  local node=$1 t0 started; t0=$(now)
  docker restart "$P-$node" >/dev/null
  until on "$node" systemctl is-active kubelet >/dev/null 2>&1; do sleep 0.5; done
  # The agent stores the node's document again; until then the tunnel runs on the last one applied.
  tunnels
  calico() { k ws -n kube-system get pods -l k8s-app=calico-node --field-selector "spec.nodeName=$node" -o jsonpath="{.items[0].status.containerStatuses[0].$1}" 2>/dev/null; }
  calico_restarted() {
    started=$(calico state.running.startedAt) || return 1
    [[ -n $started && $(date -d "$started" +%s) -ge ${t0%.*} && $(calico ready) == true ]]
  }
  until calico_restarted; do sleep 2; done
  stamp "$node: calico-node Ready again $(since "$t0") after the restart; nobody touched the machine"
  k ws wait --for=condition=Ready "node/$node" --timeout=180s
}

# vip NODE...: from a robot's host network, the Service address of the API.
# A robot's own address is the same on every robot; an answer that came back
# is one that found its robot. First as a process of the host, then as a
# host-network pod.
vip() {
  local node
  for node in "$@"; do
    echo "$node: robot0 $(on "$node" sh -c "ip -4 -o addr show dev robot0 | awk '{print \$4}'"), default route: $(on "$node" ip -4 route show default)"
    echo "$node host -> https://10.243.0.1:443/version: $(on "$node" curl -sk -m 5 -o /dev/null -w '%{http_code} in %{time_total}s' https://10.243.0.1:443/version || echo FAILED)"
    import_images "$node" < <(docker save --platform linux/amd64 busybox:1.36)
    k ws delete pod "vip-$node" --ignore-not-found --wait >/dev/null
    k ws apply -f - >/dev/null <<POD
apiVersion: v1
kind: Pod
metadata: {name: vip-$node}
spec:
  nodeName: $node
  hostNetwork: true
  restartPolicy: Never
  tolerations: [{operator: Exists}]
  containers:
  - name: ask
    image: docker.io/library/busybox:1.36
    imagePullPolicy: Never
    command: [sh, -c, "nc -w 5 \$KUBERNETES_SERVICE_HOST \$KUBERNETES_SERVICE_PORT </dev/null && echo connected to \$KUBERNETES_SERVICE_HOST:\$KUBERNETES_SERVICE_PORT"]
POD
    k ws wait --for=jsonpath='{.status.phase}'=Succeeded "pod/vip-$node" --timeout=90s >/dev/null || k ws describe pod "vip-$node" | tail -5
    echo "$node host-network pod: $(k ws logs "vip-$node" | tr -s ' \n' ' ')"
  done
}

# The machines, containers with systemd, and the installer's modes run on them. Sourced by control-plane.sh.

# machine NAME: a machine with systemd and a containerd and nothing of
# Kubernetes. Its /etc/hosts is a file of its own, as a machine's is: docker
# writes a container's anew at every start.
machine() {
  local name=$1
  docker rm -f -v "$P-$name" >/dev/null 2>&1 || true
  printf '127.0.0.1 localhost\n%s %s\n' "${IP[$name]}" "$name" > "$D/hosts-$name"
  docker run -d --name "$P-$name" --hostname "$name" --network kind --ip "${IP[$name]}" --privileged --cgroupns=private \
    --tmpfs /run --tmpfs /tmp -v /var -v /lib/modules:/lib/modules:ro -v /boot:/boot:ro \
    -v "$D/hosts-$name:/etc/hosts" -v "$D/storage:/mnt/site" "$NODE_IMAGE" >/dev/null
  until on "$name" systemctl is-active containerd >/dev/null 2>&1; do sleep 0.5; done
  on "$name" sh -c 'systemctl disable --now kubelet >/dev/null 2>&1
    rm -rf /etc/systemd/system/kubelet.service* /usr/lib/systemd/system/kubelet.service* /etc/kubernetes /var/lib/kubelet /opt/cni/bin/*
    rm -f /usr/bin/kubeadm /usr/bin/kubelet /usr/bin/kubectl
    systemctl daemon-reload'
}

# robot_shape NODE: what makes a machine a robot's computer on the network.
# Its address is the same on every robot (the robot's own network), and what
# it sends leaves through the robot's other computer, which translates it:
# here an interface with that address, the default route with it as source,
# and the translation on the way out. Set again on every boot, as a machine's
# network configuration is.
robot_shape() {
  on "$1" sh -c 'cat > /usr/local/sbin/robot-network && chmod 755 /usr/local/sbin/robot-network' <<SHAPE
#!/bin/sh
ip link add robot0 type dummy 2>/dev/null
ip addr replace $ROBOT_INNER/24 dev robot0 && ip link set robot0 up
until ip -4 route show default | grep -q via; do sleep 0.2; done
ip route replace default via \$(ip -4 route show default | awk '{print \$3; exit}') dev eth0 src $ROBOT_INNER
translation="POSTROUTING -o eth0 -s $ROBOT_INNER -j MASQUERADE"
iptables -t nat -C \$translation 2>/dev/null || iptables -t nat -A \$translation
SHAPE
  on "$1" sh -c 'cat > /etc/systemd/system/robot-network.service' <<'UNIT'
[Unit]
Before=rlark-station-gateway.service kubelet.service
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/sbin/robot-network
[Install]
WantedBy=multi-user.target
UNIT
  on "$1" sh -c 'systemctl daemon-reload; systemctl enable --now robot-network >/dev/null 2>&1; ip -4 route show default'
}

# import_images NODE: the image archive on standard input into the runtime of
# NODE's kubelet, found as the installer finds it (bootstrap/lib-runtime.sh).
import_images() {
  on "$1" sh -c 'cd /var/lib/rlark/bootstrap; . ./lib.sh; . ./lib-runtime.sh
    SOCKET=$(kubelet_socket)
    "$(ctr_of "$SOCKET")" -a "$SOCKET" -n k8s.io images import - >/dev/null'
}

# run_cp NODE [undo|check] [NAME=VALUE ...]: the mode, as the person's one command
# runs it, except that the installer shares the machine's namespaces by
# container name, the machine being a container without a docker of its own.
# DOCKER_ARGS are further flags of that docker run.
run_cp() {
  local node=$1 action= pair env=(); shift
  if [[ ${1:-} =~ ^(undo|check|handover|resume)$ ]]; then
    action=$1
    shift
  fi
  for pair in "$@"; do env+=(-e "$pair"); done
  docker run --rm --name "$P-run-$node" --privileged --net="container:$P-$node" --pid="container:$P-$node" \
    ${DOCKER_ARGS:-} "${env[@]}" "$INSTALLER" control-plane $action
}
robot_cp() { run_cp "$1" "${@:2}" CONTROL_PLANE_NAME=$ROBOT "${ROBOT_SUBNETS[@]}" ETCD_SNAPSHOT_DIR=/mnt/site/etcd-robot; }

# admit NODE CONTROL_PLANE API_SERVER: what admit-node.sh, the
# controller and Station API do for a machine: a code, and once the machine
# has shown its key, the tunnel for it and for its peers and a join token.
# Prints the code; the answer is written in the background.
admit() {
  local node=$1 cp=$2 api=$3 code
  code=$(head -c 512 /dev/urandom | tr -dc 'a-z0-9' | cut -c1-8)
  (
    until [[ -s $D/stub/redeem/$code.key ]]; do sleep 0.5; done
    cp "$D/stub/redeem/$code.key" "$D/keys/$node"
    tunnels
    token=${BAD_TOKEN:-$(on "$cp" env PATH=/opt/rlark/bin:/usr/bin:/bin kubeadm token create --ttl 30m)}
    hash=sha256:$(on "$cp" cat /etc/kubernetes/pki/ca.crt | openssl x509 -pubkey -noout |
      openssl pkey -pubin -outform der | sha256sum | cut -d' ' -f1)
    cat > "$D/stub/answers/$code.json.part" <<ANSWER
{"state":"ready","cluster_id":"cpr","node_name":"$node","tunnel_address":"${TUN[$node]}","config":$(cat "$D/tunnel-$node.json"),
 "join":{"api_server":"$api","token":"$token","ca_cert_hash":"$hash"},
 "labels":"${LABELS:-}","taints":"${TAINTS:-}"}
ANSWER
    mv "$D/stub/answers/$code.json.part" "$D/stub/answers/$code.json"
  ) >>"$D/admit.log" 2>&1 &
  echo "$code"
}
# as_robot NODE COMMAND...: COMMAND (admit, worker) with the labels and the taint of the robot NODE.
as_robot() {
  LABELS=rlark.io/node-category=robot,rlark.io/robot-id=$1 TAINTS=rlark.io/node-category=robot:NoSchedule "${@:2}"
}
# worker NODE CONTROL_PLANE API_SERVER: the installer's worker mode on a machine, with the volumes VOLUMES.
worker() {
  local code; code=$(admit "$@")
  docker run --rm --name "$P-run-$1" --privileged --net="container:$P-$1" --pid="container:$P-$1" -v "$D/pki/ca.crt:/ca.crt:ro" \
    -e RLARK_SERVER=https://$P-station-api:18443 -e RLARK_CODE="$code" -e NODE_VOLUMES="${VOLUMES:-}" "$INSTALLER"
}
# join_worker NODE CONTROL_PLANE: NODE, made if it is not there, is a Ready worker of the robot cluster.
join_worker() {
  ! exists "$1" || return 0
  machine "$1"
  worker "$1" "$2" "$ROBOT:6443"
  k "$2" wait --for=condition=Ready "node/$1" --timeout=180s
}

#!/bin/sh
# control-plane.sh's pre-flight: every refusal comes before anything is changed.
# Sourced by control-plane.sh.

# unanswered: this machine dials peers of the site tunnel and none has
# answered it. No node would reach a control plane here. (The first machine
# of a site dials nobody.)
unanswered() {
  grep -q '"endpoint"' "$(tunnel_document)" || return 1
  ! "$B/bin/station-gateway" --config "$(tunnel_document)" --status 2>/dev/null | grep -q '"lastHandshake":"'
}
# tunnel_is_up: the interface is there and holds no other address than ADDRESS, as an
# earlier membership's would.
tunnel_is_up() {
  held=$(tunnel_ip | head -1)
  ip link show dev "$TUNNEL_INTERFACE" >/dev/null 2>&1 && [ "${held:-$ADDRESS}" = "$ADDRESS" ]
}
# old_api: the API server of the cluster the machine is a node of.
old_api() { sed -n 's/^ *server: //p' $K/kubelet.conf; }

preflight_settings() {
  [ -n "$name" ] || fail "CONTROL_PLANE_NAME is required: the name every node reaches the control plane at," \
    "cp.<cluster-id>.rlark.internal. It goes into the certificates and into every node's kubeconfig, and is what lets" \
    "the control plane move to another machine later"
  # A DNS name has a letter, which an address has not.
  { echo "$name" | grep -q -E '^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$' && echo "$name" | grep -q '[a-z]'; } ||
    fail "CONTROL_PLANE_NAME=$name is not a name. An address is not accepted: a control plane that is known by an" \
      "address cannot move without every node's certificates and kubeconfig changing"
  [ -n "${POD_SUBNET:-}" ] && [ -n "${SERVICE_SUBNET:-}" ] ||
    fail "POD_SUBNET and SERVICE_SUBNET are required: the cluster's pod and Service networks, which no other cluster of" \
      "the site may use"
  if [ -e $K/manifests/kube-apiserver.yaml ] && [ ! -e "$S/init-started" ]; then
    fail "this machine is the control plane of a cluster already" \
      "($(sed -n 's/^ *server: //p' $K/admin.conf 2>/dev/null)): that cluster ends when it leaves, which is not this" \
      "command's to decide"
  fi
  if [ -e $K/kubelet.conf ]; then
    have=$(kubelet_version "$kubelet")
    [ "$have" = "$VERSION" ] ||
      fail "this machine's kubelet is $have and this installer's Kubernetes is $VERSION. Upgrade the node in its" \
        "cluster to $VERSION first (upgrade-cluster.sh), or use the installer of $have"
  fi
}

# preflight_tunnel: the machine has an address in the site tunnel, comes back with it
# after a reboot, is answered there, and is where the site network says the control plane is.
preflight_tunnel() {
  [ -n "$ADDRESS" ] ||
    fail "this machine has no address in the site tunnel: $TUNNEL_INTERFACE has none, and neither" \
      "/var/lib/station/wg/last-applied.json nor /etc/rlark/station/bootstrap.json holds a tunnel configuration. The" \
      "nodes reach the control plane through the tunnel: enroll the machine in the site network first"
  modprobe wireguard || fail "the kernel has no wireguard module"
  # After a reboot a host service runs the tunnel, one there is or one this installer makes from a configuration.
  systemctl is-enabled rlark-station-gateway >/dev/null 2>&1 ||
    [ -e /var/lib/station/wg/last-applied.json ] || [ -e /etc/rlark/station/bootstrap.json ] ||
    fail "the tunnel on $TUNNEL_INTERFACE is run by a pod of the cluster this machine would leave, and its" \
      "configuration is not kept on the machine (/var/lib/station/wg/last-applied.json): the tunnel would not come" \
      "back after a reboot"
  # A tunnel that is up already is asked now; one this installer starts, when it
  # has, also in the place of an earlier membership's.
  if tunnel_is_up && unanswered; then
    fail "no peer of the site tunnel that this machine dials has answered it on $TUNNEL_INTERFACE: no node would reach" \
      "a control plane here. $B/bin/station-gateway --config $(tunnel_document) --status"
  fi
  # The node a control plane was handed over to does not wait to be named: the
  # other nodes learn the name's new address from their agents, whom Station
  # API knows by asking their cluster's API, and that is this machine now.
  elsewhere=$(named_elsewhere "$name" "$ADDRESS")
  if [ -z "${FROM_CONTROL_PLANE:-}" ] && [ -n "$elsewhere" ]; then
    fail "the site network gives $name another address than this machine's $ADDRESS ($elsewhere): every other node" \
      "would look for the control plane there. Change the SiteNetwork (names) first"
  fi
}

# preflight_disk: room for the images and etcd, which a small disk may lack with a fifth of it free (disk).
preflight_disk() {
  if initialized; then return 0; fi
  disk
  [ "$(df -k --output=avail /var/lib | tail -1)" -ge 10485760 ] ||
    fail "/var/lib has less than 10 GiB free: etcd and the images need them"
}

# reservation_defaults TOTAL CPUS NEED: SYSTEM_RESERVED_* where they are not given, for a
# machine of TOTAL Mi and CPUS CPUs. One that runs the control plane alone keeps all but the
# NEED Mi the control plane may use.
reservation_defaults() {
  total=$1 cpus=$2 need=$3
  if [ "$WORKLOADS" = yes ]; then
    : "${SYSTEM_RESERVED_MEMORY:=$(( total > 131072 ? 16384 : total / 8 ))Mi}"
    : "${SYSTEM_RESERVED_CPU:=$(( cpus > 16 ? 4 : cpus / 4 ))}"
  else
    : "${SYSTEM_RESERVED_MEMORY:=$(( total > need ? total - need : 0 ))Mi}"
    : "${SYSTEM_RESERVED_CPU:=$(( cpus > 8 ? cpus - 4 : cpus / 2 ))}"
  fi
}

# Memory. The control plane's share is bounded twice: each component by its
# limit, and all pods together by what is not reserved for the system (the
# kubelet enforces it on their common cgroup). Pods get no swap.
preflight_resources() {
  total=$(( $(awk '/^MemTotal:/ {print $2}' /proc/meminfo) / 1024 ))
  available=$(( $(awk '/^MemAvailable:/ {print $2}' /proc/meminfo) / 1024 ))
  need=$(( $(echo "$RESOURCES" | awk '{sum += $5} END {print sum}') + 1024 ))
  reservation_defaults "$total" "$(nproc)" "$need"
  case $SYSTEM_RESERVED_MEMORY in
  *Gi) reserved=$(( ${SYSTEM_RESERVED_MEMORY%Gi} * 1024 )) ;;
  *Mi) reserved=${SYSTEM_RESERVED_MEMORY%Mi} ;;
  *) fail "SYSTEM_RESERVED_MEMORY=$SYSTEM_RESERVED_MEMORY: give it in Gi or Mi" ;;
  esac
  [ $(( total - reserved )) -ge $need ] ||
    fail "reserving $SYSTEM_RESERVED_MEMORY for the system leaves Kubernetes $(( total - reserved )) Mi of this" \
      "machine's $total Mi, and the control plane may use $need Mi (the limits of its four components and 1 Gi for the" \
      "cluster's own pods). Reserve less (SYSTEM_RESERVED_MEMORY), or use a machine with more memory"
  if ! initialized && [ "$available" -lt $need ]; then
    fail "only $available Mi of this machine's memory are available now (MemAvailable; swap is not counted, pods get" \
      "none), and the control plane may use $need Mi: what runs on the machine already would pay for it. Free memory," \
      "then run this again"
  fi
}

preflight_machine() {
  if initialized; then
    [ "$(cat "$S/cluster")" = "$(made_with)" ] ||
      fail "this machine is a control plane already, made with: $(cat "$S/cluster"). Its name, networks, address and" \
        "node name are not changed by running this again"
  else
    [ -e "$S/init-started" ] || preflight_nothing_in_the_way
    if [ -n "${FROM_SNAPSHOT:-}" ]; then preflight_snapshot; fi
    if [ -n "${FROM_CONTROL_PLANE:-}" ]; then preflight_handed_over; fi
  fi
  at=$ETCD_SNAPSHOT_DIR
  until [ -e "$at" ]; do at=$(dirname "$at"); done
  [ -d "$at" ] && [ -w "$at" ] || fail "ETCD_SNAPSHOT_DIR=$ETCD_SNAPSHOT_DIR cannot be written"
}

# subnet_free SUBNET: the machine has no route into it or around it. The default route is
# around everything, and the routes bird made are a cluster's own.
subnet_free() {
  routes=$(
    { ip -4 route show root "$1"; ip -4 route show match "$1"; } |
      grep -v -E '^default |proto bird' | sort -u | tr '\n' ';'
  )
  [ -z "$routes" ] ||
    fail "$1 is in use on this machine's networks already ($routes): the cluster's pod and Service networks must be free"
}
# port_free PORT: no process listens on it.
port_free() {
  ports_closed "$1" && return 0
  holder=$(ss -Hltnp "sport = :$1" | sed -n 's/.*users:(("\([^"]*\)".*/\1/p' | head -1)
  fail "port $1 is in use on this machine ($holder); the control plane needs it"
}
# preflight_nothing_in_the_way: the cluster's networks, the control plane's ports
# and etcd's directory are free on this machine.
preflight_nothing_in_the_way() {
  # A worker of the cluster it takes over, or one that was until an earlier run, has that cluster's pod routes.
  if [ -z "$own_cluster" ] && [ ! -e "$S/took-over" ]; then
    subnet_free "$POD_SUBNET"
    subnet_free "$SERVICE_SUBNET"
  fi
  for port in 6443 2379 2380 10257 10259; do port_free $port; done
  [ -z "$(ls -A /var/lib/etcd 2>/dev/null)" ] ||
    fail "/var/lib/etcd holds data that this installer did not put there; move it away"
}

preflight_snapshot() {
  [ -n "$(newest_snapshot "$FROM_SNAPSHOT")" ] && [ -e "$FROM_SNAPSHOT/pki.tar" ] ||
    fail "FROM_SNAPSHOT=$FROM_SNAPSHOT holds no etcd-*.db with a pki.tar: it is the directory another control plane's" \
      "snapshot service writes"
}
# preflight_handed_over: a snapshot that is on the machine already is of the cluster it is a node of. One an
# earlier takeover left may be another's, and would not be fetched again. A machine that has left has no CA to
# compare with until the snapshot gives it one.
preflight_handed_over() {
  if [ ! -e $HANDOVER/pki.tar ] || [ ! -s $K/pki/ca.crt ]; then return 0; fi
  trusts_ca_of $HANDOVER ||
    fail "$HANDOVER holds the snapshot of another cluster than the one this machine is a node of, left by an earlier" \
      "takeover: remove that directory and run this again. Nothing was changed"
}

# runtime_socket: the runtime of the machine's kubelet, the one an earlier run found; none
# on a machine that is no node: it gets one of its own.
runtime_socket() {
  if [ -e "$S/socket" ]; then
    cat "$S/socket"
  elif [ -e $K/kubelet.conf ]; then
    kubelet_socket
  fi
}
# preflight_runtime: after a reboot the control plane comes back only if the runtime
# of the machine's kubelet does.
preflight_runtime() {
  # A machine that is no node, or whose runtime an earlier run found.
  if [ ! -e $K/kubelet.conf ] || [ -e "$S/socket" ]; then return 0; fi
  unit=$(sed -n 's#.*/\([^/]*\.service\)$#\1#p' "/proc/$(socket_pid "$SOCKET")/cgroup" | head -1)
  systemctl is-enabled "$unit" >/dev/null 2>&1 ||
    fail "the container runtime of this node ($SOCKET, ${unit:-not a service}) is not started at boot: after a reboot" \
      "the control plane would not come back. systemctl enable $unit"
  if [ -z "$own_cluster" ] && ! old get node "$node" >/dev/null 2>&1; then
    fail "the cluster this machine is a node of does not answer its kubelet ($(old_api)): the node cannot be drained" \
      "there. Nothing was changed"
  fi
}

preflight_passed() {
  swap=$(awk 'NR > 1 {sum += $3} END {print int(sum / 1048576)}' /proc/swaps)
  stamp "pre-flight passed: $NODE_NAME becomes the control plane at $name ($ADDRESS, Kubernetes $VERSION); the system" \
    "keeps $SYSTEM_RESERVED_MEMORY and $SYSTEM_RESERVED_CPU CPUs; swap ($swap Gi) stays as it is and pods get none"
}
# checked_only: what "control-plane check" says after the pre-flight.
checked_only() {
  if initialized; then
    outcome="This machine is the control plane at $name."
  elif [ -e $K/kubelet.conf ]; then
    outcome="This machine would leave the cluster it is a node of ($(old_api)) and become the control plane at $name."
  else
    outcome="This machine can become the control plane at $name."
  fi
  echo "Checked only: nothing was changed. $outcome"
}

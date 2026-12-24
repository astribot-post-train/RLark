# What the scripts of the bundle do the same way: what they say and wait for, what a
# machine is as a node, and what is kept of it. The parts of making one are beside this
# file: lib-tunnel.sh, lib-runtime.sh, lib-volumes.sh (volumes, volume_make, volume_mount)
# and lib-kubelet.sh. Sourced, not run.
B=/var/lib/rlark/bootstrap
started=$(date +%s)
stamp() { echo "$(date +%T) +$(( $(date +%s) - started ))s $*"; }
fail() { echo "$(date +%T) FAILED: $*" >&2; exit 1; }
# wait_for TRIES SECONDS COMMAND...: COMMAND, quiet, until it succeeds, at most
# TRIES tries SECONDS apart; false if it never did.
wait_for() {
  left=$1 pause=$2; shift 2
  until "$@" >/dev/null 2>&1; do
    left=$((left - 1)); [ $left -gt 0 ] || return 1; sleep "$pause"
  done
}
# retry TRIES SECONDS FAILURE COMMAND...: wait_for, and the run fails with FAILURE.
retry() { failure=$3; tries=$1 pause=$2; shift 3; wait_for "$tries" "$pause" "$@" || fail "$failure"; }
# logged LOG FAILURE COMMAND...: COMMAND with its output in LOG; when it fails, the
# end of LOG is shown and the run fails with FAILURE.
logged() {
  log=$1 failure=$2; shift 2
  "$@" > "$log" 2>&1 || { tail -25 "$log" >&2; fail "$failure"; }
}
# update_file SOURCE TARGET: TARGET holds what SOURCE does; true if it had to be written.
update_file() {
  ! cmp -s "$1" "$2" || return 1
  cp "$1" "$2" || fail "write $2"
}
# replace_binary SRC DST: atomically install SRC over DST so a running binary is not overwritten in place.
replace_binary() { install -m 755 "$1" "$2.new" && mv "$2.new" "$2"; }
# restore_kubelet_binaries KEEP BIN: put back kubelet (and kubectl, if kept) from KEEP/bin into BIN.
restore_kubelet_binaries() {
  replace_binary "$1/bin/kubelet" "$2/kubelet"
  [ ! -e "$1/bin/kubectl" ] || replace_binary "$1/bin/kubectl" "$2/kubectl"
}
# kubelet_healthy: the node's kubelet answers its local health probe.
kubelet_healthy() { curl -fsS -m 2 http://127.0.0.1:10248/healthz >/dev/null 2>&1; }

# hosts_name ADDRESS NAME: /etc/hosts holds the one line "ADDRESS NAME # rlark
# control-plane" (none without an address): a control plane's name must resolve
# on its own machine before any site network declares it. The file is written
# over in place, so it is never missing or empty in between.
hosts_name() {
  line=${1:+$1 $2 # rlark control-plane}
  [ "$(grep ' # rlark control-plane$' /etc/hosts)" != "$line" ] || return 0
  {
    grep -v ' # rlark control-plane$' /etc/hosts || true
    [ -z "$line" ] || echo "$line"
  } > "$B/hosts"
  dd if="$B/hosts" of=/etc/hosts conv=notrunc 2>/dev/null && truncate -s "$(wc -c < "$B/hosts")" /etc/hosts
  changed=hosts
}

# ports_closed PORT...: no process listens on any of the TCP ports.
ports_closed() { for port in "$@"; do [ -z "$(ss -Hltn "sport = :$port")" ] || return 1; done; }
# socket_pid SOCKET: the process that serves a unix socket.
socket_pid() { ss -Hxlp | awk -v s="$(readlink -f "$1")" '$5 == s' | sed -n 's/.*pid=\([0-9]*\).*/\1/p'; }
# port_pid PORT: the process that listens on a TCP port.
port_pid() { ss -Hltnp "sport = :$1" | sed -n 's/.*pid=\([0-9]*\).*/\1/p' | head -1; }
# ctr_of SOCKET: the ctr beside the containerd that serves the socket. A
# machine's containerd need not be in the PATH, nor be the only one.
ctr_of() { echo "$(dirname "$(readlink "/proc/$(socket_pid "$1")/exe")")/ctr"; }

# runtime_endpoint: the runtime socket this node's kubelet is configured with,
# or nothing: its flag, or where kubeadm 1.34 on keeps it (NodeLocalCRISocket:
# instance-config.yaml, merged into config.yaml).
runtime_endpoint() {
  { sed -n 's/.*--container-runtime-endpoint=unix:\/\/\([^ "]*\).*/\1/p' /var/lib/kubelet/kubeadm-flags.env
    sed -n 's#^containerRuntimeEndpoint: *"\{0,1\}unix://\([^"]*\)"\{0,1\} *$#\1#p' /var/lib/kubelet/config.yaml /var/lib/kubelet/instance-config.yaml; } 2>/dev/null | head -1
}
# kubelet_socket: that socket, which is there.
kubelet_socket() {
  socket=$(runtime_endpoint)
  [ -S "$socket" ] || fail "cannot find the node's container runtime socket"
  echo "$socket"
}

# kube_reset KUBEADM SOCKET LOG [WHAT]: the kubelet stopped, the node's Kubernetes
# state reset with the runtime at SOCKET, and its CNI configuration gone; a
# failure is reported as WHAT.
kube_reset() {
  systemctl stop kubelet 2>/dev/null || true
  logged "$3" "${4:-kubeadm reset}; its log is $3" "$1" reset --force ${2:+--cri-socket "unix://$2"}
  rm -rf /etc/cni/net.d/*
}

# node_name: the name this machine has as a node: its kubelet's flag, else the hostname.
node_name() {
  cat /var/lib/kubelet/kubeadm-flags.env /etc/default/kubelet /etc/sysconfig/kubelet 2>/dev/null |
    sed -n 's/.*--hostname-override=\([^ "]*\).*/\1/p' | head -1 | grep . || hostname | tr '[:upper:]' '[:lower:]'
}

# etcdctl NODE ARGS...: etcdctl in the etcd pod of the control-plane node NODE, as the cluster's administrator.
etcdctl() {
  etcd_pod=etcd-$1; shift
  kubectl --kubeconfig /etc/kubernetes/admin.conf -n kube-system exec "$etcd_pod" -- etcdctl --endpoints https://127.0.0.1:2379 \
    --cacert /etc/kubernetes/pki/etcd/ca.crt --cert /etc/kubernetes/pki/etcd/server.crt --key /etc/kubernetes/pki/etcd/server.key "$@"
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

# keep_old_cluster: what makes this machine a node of the cluster it is in,
# kept in $OLD before it leaves (control-plane.sh leave; install.sh, RLARK_MIGRATE);
# restore_old_cluster puts it back and starts the old kubelet with its old identity.
keep_old_cluster() {
  rm -rf "$OLD" && install -d "$OLD/kubelet" "$OLD/units"
  cp -a /etc/kubernetes "$OLD/etc-kubernetes"
  cp -a /var/lib/kubelet/config.yaml /var/lib/kubelet/kubeadm-flags.env /var/lib/kubelet/pki "$OLD/kubelet/"
  [ ! -e /etc/systemd/system/kubelet.service ] || cp -a /etc/systemd/system/kubelet.service "$OLD/units/"
  [ ! -d /etc/systemd/system/kubelet.service.d ] || cp -a /etc/systemd/system/kubelet.service.d "$OLD/units/"
  [ ! -d /etc/cni/net.d ] || cp -a /etc/cni/net.d "$OLD/cni-net.d"
  ! systemctl is-enabled rlark-station-gateway >/dev/null 2>&1 || touch "$OLD/had-host-gateway"
}
restore_old_cluster() {
  rm -f /etc/systemd/system/kubelet.service /etc/systemd/system/kubelet.service.d/zz-rlark.conf
  [ ! -e "$OLD/units/kubelet.service" ] || cp -a "$OLD/units/kubelet.service" /etc/systemd/system/
  if [ -d "$OLD/units/kubelet.service.d" ]; then
    rm -rf /etc/systemd/system/kubelet.service.d
    cp -a "$OLD/units/kubelet.service.d" /etc/systemd/system/
  fi
  rm -rf /etc/kubernetes && cp -a "$OLD/etc-kubernetes" /etc/kubernetes
  install -d /var/lib/kubelet && cp -a "$OLD/kubelet/." /var/lib/kubelet/
  # The directory itself stays: the container runtime watches it, and would
  # never see what is written into a new one in its place.
  if [ -d "$OLD/cni-net.d" ]; then
    install -d /etc/cni/net.d
    rm -rf /etc/cni/net.d/*
    cp -a "$OLD/cni-net.d/." /etc/cni/net.d/
  fi
  # The old cluster's own gateway pod takes the tunnel again.
  [ -e "$OLD/had-host-gateway" ] || systemctl disable --now rlark-station-gateway >/dev/null 2>&1 || true
  systemctl daemon-reload
  systemctl start kubelet
}

# node_install SETTINGS STATE: the node's annotations, written with the kubelet's
# credentials: the spec (the bundle's tag and a digest of the site settings, the
# same on every node of a kind) and the state ("ok" or a short reason). The digest
# stays on the node for the upgrade, which changes the bundle and not the settings.
node_install() {
  install -d /etc/rlark
  printf '%s' "$1" | sha256sum | cut -c1-12 > /etc/rlark/node-install
  kubectl --kubeconfig /etc/kubernetes/kubelet.conf annotate node "$NODE_NAME" --overwrite \
    "rlark.io/node-install-spec=$(cat "$B/tag").$(cat /etc/rlark/node-install)" "rlark.io/node-install-state=$2" "rlark.io/node-volumes=${NODE_VOLUMES:-}" >/dev/null
}

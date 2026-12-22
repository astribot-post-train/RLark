# What install.sh (a machine becomes a worker) and control-plane.sh (a machine
# becomes a control plane) do the same way. Sourced, not run.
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

# node_address HOST: the address this machine registers its node with, the one
# it reaches its cluster's API (HOST) from: its LAN or VPC address where the API
# is there, its tunnel address where the API is a name of the tunnel. A node known
# by another address than its peers' answers them from where they do not expect it.
node_address() {
  target=$(getent ahostsv4 "$1" | awk 'NR == 1 {print $1}')
  [ -n "$target" ] || fail "this machine cannot resolve $1, its cluster's API"
  ip -4 route get "$target" | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -1
}

# tunnel_ip: the addresses the tunnel interface holds now.
tunnel_ip() { ip -4 -o addr show dev "$TUNNEL_INTERFACE" 2>/dev/null | awk '{print $4}' | cut -d/ -f1; }

# tunnel_of_before ADDRESS: the interface an earlier join left under another
# address goes. station-gateway never moves an interface to another address, so
# the join would go on over the old tunnel, at an address the site no longer gives.
tunnel_of_before() {
  before=$(tunnel_ip | head -1)
  [ -n "$before" ] && [ "$before" != "$1" ] || return 0
  systemctl stop rlark-station-gateway 2>/dev/null || true
  ip link del "$TUNNEL_INTERFACE" || fail "the tunnel interface $TUNNEL_INTERFACE of an earlier join ($before) cannot be removed"
  stamp "the tunnel interface of an earlier join ($before) is removed: this join's address is $1"
}

# tunnel_address_is ADDRESS: the tunnel runs on the document of this join.
tunnel_address_is() {
  tunnel_ip | grep -qx "$1" ||
    fail "$TUNNEL_INTERFACE does not hold this join's tunnel address $1 ($(tunnel_ip | tr '\n' ' ')): journalctl -u rlark-station-gateway says why the document was not taken"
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

# tunnel_service: the site tunnel as a host service, started before the kubelet
# on every boot, on the agent's configuration once the node has enrolled and the
# administrator's document until then. It keeps the site's names in /etc/hosts and
# its name servers in /etc/rlark/station/resolv.conf. One running as written is left alone.
tunnel_service() {
  install -d /etc/rlark/station
  cat > "$B/rlark-station-gateway.service" <<UNIT
[Unit]
Description=RLark site-node tunnel
After=network-online.target
Wants=network-online.target
Before=kubelet.service

[Service]
ExecStartPre=/bin/sh -c 'mkdir -p /run/station-network /run/station-observation && chown 65532 /run/station-network'
ExecStart=/opt/rlark/bin/station-gateway --config /etc/rlark/station/bootstrap.json --computed-config /run/station-network/config.json --identity-file /run/station-observation/identity.json --observation-file /run/station-observation/wireguard.json --prune-routes --hosts-file /etc/hosts --resolv-file /etc/rlark/station/resolv.conf
ExecStartPost=/bin/sh -c 'for i in \$(seq 100); do ip -4 addr show dev $TUNNEL_INTERFACE 2>/dev/null | grep -q inet && exit 0; sleep 0.2; done; exit 1'
Restart=always
RestartSec=2

[Install]
WantedBy=multi-user.target
UNIT
  if cmp -s "$B/rlark-station-gateway.service" /etc/systemd/system/rlark-station-gateway.service &&
    systemctl is-enabled rlark-station-gateway >/dev/null 2>&1 && systemctl is-active rlark-station-gateway >/dev/null 2>&1; then return 0; fi
  cp "$B/rlark-station-gateway.service" /etc/systemd/system/rlark-station-gateway.service
  systemctl daemon-reload
  systemctl enable rlark-station-gateway >/dev/null 2>&1
  systemctl restart rlark-station-gateway || fail "the tunnel service did not start: journalctl -u rlark-station-gateway"
  # Its first pass also writes the names and the name servers, which the next steps read.
  for try in $(seq 100); do [ -e /etc/rlark/station/resolv.conf ] && break; sleep 0.2; done
  changed=tunnel
}

# kernel: the modules and settings a node's pod network and its pods need,
# now and at every boot, whatever container runtime the node has.
kernel() {
  for module in overlay br_netfilter; do modprobe $module || fail "the kernel has no $module module"; done
  printf '%s\n' overlay br_netfilter wireguard > /etc/modules-load.d/rlark.conf
  # inotify instances and watches are counted for the whole machine, all its
  # pods together: the kernel's 128 instances are used up by some tens of
  # pods ("too many open files"). A machine's higher limit is kept.
  {
    printf '%s\n' 'net.ipv4.ip_forward = 1' 'net.bridge.bridge-nf-call-iptables = 1'
    for limit in max_user_instances=1024 max_user_watches=524288; do
      held=$(sysctl -n "fs.inotify.${limit%=*}")
      [ "$held" -gt "${limit#*=}" ] || held=${limit#*=}
      echo "fs.inotify.${limit%=*} = $held"
    done
  } > /etc/sysctl.d/90-rlark.conf
  sysctl -q -p /etc/sysctl.d/90-rlark.conf
  # A distribution whose policy for fusermount3 names the directories it may mount in (Ubuntu 25.04 and later): the
  # kubelet's, where the pods' storage volumes (csi-driver-rclone) are FUSE mounts, gets its home directories' rules.
  if [ -e /etc/apparmor.d/fusermount3 ] && ! grep -q /var/lib/kubelet /etc/apparmor.d/local/fusermount3 2>/dev/null; then
    sed -n 's#@{HOME}/\*\*/,$#/var/lib/kubelet/**/,#p' /etc/apparmor.d/fusermount3 >> /etc/apparmor.d/local/fusermount3
    apparmor_parser -r /etc/apparmor.d/fusermount3 || fail "apparmor_parser refused /etc/apparmor.d/fusermount3"
  fi
}

# own_runtime: the bundle's containerd for the kubelet (containerd-fleet): every
# node runs the runtime its installer has, whatever the machine came with. The
# machine's docker and its containerd are not touched, nor restarted.
own_runtime() {
  SOCKET=/run/containerd-fleet/containerd.sock
  [ ! -S $SOCKET ] || ! systemctl is-enabled containerd-fleet >/dev/null 2>&1 || return 0
  install -d /etc/containerd-fleet
  /opt/rlark/bin/containerd config default | sed \
    -e 's#/var/lib/containerd#/var/lib/containerd-fleet#g' \
    -e 's#/run/containerd#/run/containerd-fleet#g' \
    -e 's#/etc/containerd/conf.d#/etc/containerd-fleet/conf.d#' \
    -e 's#SystemdCgroup = false#SystemdCgroup = true#' \
    -e "s#registry.k8s.io/pause:[0-9.]*#$(cat "$B"/images/pause.ref)#" \
    -e "s#^\\( *config_path = \\).*#\\1'/etc/containerd-fleet/certs.d'#" \
    > /etc/containerd-fleet/config.toml
  cat > /etc/systemd/system/containerd-fleet.service <<UNIT
[Unit]
Description=containerd for the RLark kubelet
After=network.target

[Service]
# The shim and runc are found beside it.
Environment=PATH=/opt/rlark/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
ExecStart=/opt/rlark/bin/containerd --config /etc/containerd-fleet/config.toml
Type=notify
Delegate=yes
# A distribution that restricts unconfined programs (Ubuntu 24.04 and later) excepts its own runc by this profile, the
# one containerd's policy for containers takes signals from. Under it, the bundle's runc gives a container that policy's
# own label, and the programs in it may signal one another. A machine that has no such profile runs as before.
AppArmorProfile=-runc
KillMode=process
Restart=always
RestartSec=5
LimitNOFILE=1048576
TasksMax=infinity

[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  systemctl enable --now containerd-fleet >/dev/null 2>&1 || fail "containerd-fleet did not start: journalctl -u containerd-fleet"
  changed=runtime
}

# registry: the bundle's certs.d, the machine's first trust in the site's registry,
# where the kubelet's runtime reads it (config_path may list several directories:
# the first). That runtime then asks the registry for an image without a
# credential: "not authorized" is the answer of a registry that was reached and
# is trusted. A site that names no registry has none to ask.
REGISTRY=registry.rlark.internal:5443
registry() {
  CTR=$(ctr_of "$SOCKET")
  config=$(tr '\0' '\n' < "/proc/$(socket_pid "$SOCKET")/cmdline" | sed -n '/^--config$/{n;p}')
  hosts=$("$(dirname "$CTR")/containerd" ${config:+--config "$config"} config dump |
    sed -n "s/^ *config_path = ['\"]\([^'\":]*\).*/\1/p" | head -1)
  if [ -d "$B/certs.d" ] && [ -n "$hosts" ]; then
    install -d "$hosts"
    cp -r "$B/certs.d/." "$hosts/"
  fi
  grep -q "[[:space:]]${REGISTRY%:*} # rlark names\$" /etc/hosts || return 0
  answer=$("$CTR" -a "$SOCKET" -n k8s.io images pull ${hosts:+--hosts-dir "$hosts"} "$REGISTRY/rlark/probe:none" 2>&1 | tail -1 || true)
  case $answer in
  *401*|*nauthorized*|*"authorization failed"*|*"access denied"*) ;;
  *x509*|*certificate*)
    fail "the container runtime at $SOCKET does not trust the site's registry $REGISTRY (it reads its registries' certificates in ${hosts:-no directory: config_path is not set in ${config:-/etc/containerd/config.toml}}): $answer" ;;
  *)
    fail "the container runtime at $SOCKET does not reach the site's registry $REGISTRY ($(getent hosts "${REGISTRY%:*}" | awk '{print $1}')): $answer" ;;
  esac
}

# import_images DIR: the archives a node needs before it can pull anything:
# DIR's, and those of DIR/<os>-<arch> for this machine's platform (the images
# the installer carries by their names, rlarkctl release archive).
import_images() {
  # This machine's platform alone: an archive saved from an image store that
  # keeps an image's index names other platforms and attestations whose
  # content it does not hold, and an import of everything fails for them.
  case $(uname -m) in aarch64) platform=linux/arm64 ;; *) platform=linux/amd64 ;; esac
  platform_dir=$(echo "$platform" | tr / -)
  # They are pinned: a kubelet under disk pressure removes the images no
  # container uses, and these are what the node cannot do without and, with
  # its registry out of reach, cannot get again.
  for archive in "$1"/*.tar "$1/$platform_dir"/*.tar; do
    [ -e "$archive" ] || continue
    "$B/bin/ctr" -a "$SOCKET" -n k8s.io images import --local --platform $platform \
      --label io.cri-containerd.pinned=pinned "$archive" > "$B/import.log" || fail "import $archive"
  done
}

# kubelet_settings: what every node's kubelet is told, as a drop-in. Swap
# stays on for the machine's own software; pods get none. Images are pulled
# four at a time: one after the other, a node that lost its images (a disk
# that was full) waits for the largest before it has the smallest.
kubelet_settings() {
  cat > "$B/10-rlark.conf" <<CONF
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
failSwapOn: false
memorySwap:
  swapBehavior: NoSwap
serializeImagePulls: false
maxParallelImagePulls: 4
CONF
  cmp -s "$B/10-rlark.conf" /etc/kubernetes/kubelet.conf.d/10-rlark.conf && return 0
  cp "$B/10-rlark.conf" /etc/kubernetes/kubelet.conf.d/10-rlark.conf
  changed=kubelet
}

# disk [MIN_FREE_PERCENT]: /var/lib keeps MIN_FREE_PERCENT (20) free once the
# new volumes are made; where the kubelet and its runtime both have volumes it
# only has to fit them.
disk() {
  need=0
  for volume in $(echo "${NODE_VOLUMES:-}" | tr , ' '); do
    [ -e "$(volume_image "$volume")" ] || need=$((need + $(volume_bytes "$volume") / 1024))
    path=$(volume_path "$volume")
    mountpoint -q "$path" || [ -z "$(ls -A "$path" 2>/dev/null)" ] ||
      fail "$path holds data and is not the volume ${volume%%=*}: the data of a node is moved into its volumes with node-volumes.sh, the node stopped meanwhile"
  done
  free=$(df -P -k /var/lib | awk -v need=$need 'NR == 2 {print int(($4 - need) * 100 / $2)}')
  at=$(df -P /var/lib | awk 'NR == 2 {print $6}')
  floor=${1:-20}
  volume_at() { echo ",${NODE_VOLUMES:-}," | grep -q ":$1,"; }
  if volume_at /var/lib/kubelet && volume_at /var/lib/containerd-fleet; then floor=0; fi
  [ -z "${NODE_VOLUMES:-}" ] || made=" once the node's volumes are made ($NODE_VOLUMES)"
  [ "$free" -ge $floor ] ||
    fail "the filesystem of /var/lib ($at) has $free % free${made:-}: the installer requires at least $floor % free. Free space on it, or give the kubelet's data and its runtime their own volumes (NODE_VOLUMES)"
  [ $floor = 0 ] || [ "$at" != "$(df -P /home | awk 'NR == 2 {print $6}')" ] ||
    stamp "note: /var/lib shares its filesystem ($at, $free % free) with /home: files written there also reduce the disk space available to the node"
}

# volumes: the node's volumes, NODE_VOLUMES="NAME=SIZE:PATH,..." (SIZE as fallocate
# reads it: 80G), each a file /var/lib/rlark/volumes/NAME.img mounted at PATH on
# every boot. Its blocks are taken when it is made, so what fills the machine's
# disk later does not fill it. A volume is never resized nor removed: a person's call.
volumes() {
  for volume in $(echo "${NODE_VOLUMES:-}" | tr , ' '); do
    volume_make "$volume"
    volume_mount "$volume"
  done
}
# volumes_kept: the volumes the kubelet's data and its runtime's are in already,
# as NODE_VOLUMES names them: a machine that was a node before has them still.
volumes_kept() {
  for path in /var/lib/kubelet /var/lib/containerd-fleet; do
    image=$(losetup -n -O BACK-FILE "$(findmnt -n -o SOURCE --mountpoint "$path")" 2>/dev/null) || continue
    case $image in /var/lib/rlark/volumes/*.img) echo "$(basename "$image" .img)=$(stat -c %s "$image"):$path" ;; esac
  done | paste -s -d , -
}
volume_bytes() { numfmt --from=iec "$(echo "${1#*=}" | cut -d: -f1)"; }
volume_image() { echo "/var/lib/rlark/volumes/${1%%=*}.img"; }
volume_path() { echo "${1#*:}"; }
volume_unit() { systemd-escape --path --suffix=mount "$(volume_path "$1")"; }
# volume_make VOLUME: its file with a filesystem, where there is none.
volume_make() {
  image=$(volume_image "$1")
  if [ -e "$image" ]; then
    [ "$(stat -c %s "$image")" = "$(volume_bytes "$1")" ] ||
      fail "the volume ${1%%=*} is $(stat -c %s "$image" | numfmt --to=iec) on this machine, not the declared $(echo "${1#*=}" | cut -d: -f1): a volume is not resized"
    return 0
  fi
  install -d /var/lib/rlark/volumes
  fallocate -l "$(volume_bytes "$1")" "$image.new" || fail "make the volume ${1%%=*} in /var/lib/rlark/volumes"
  mkfs.ext4 -q -F -m 0 -L "${1%%=*}" "$image.new" || fail "make a filesystem in the volume ${1%%=*}"
  # Empty, as the directory it takes the place of: lost+found is made again
  # by e2fsck when it needs one.
  debugfs -w -R 'rmdir lost+found' "$image.new" >/dev/null 2>&1
  mv "$image.new" "$image"
  stamp "volume ${1%%=*}: $(echo "${1#*=}" | cut -d: -f1) in $image"
}
# volume_mount VOLUME: mounted at its path, now and on every boot (disk has
# refused a path that holds data of its own; volumes.sh moves such data in).
volume_mount() {
  path=$(volume_path "$1") unit=$(volume_unit "$1")
  cat > "$B/$unit" <<UNIT
[Unit]
Description=RLark node volume ${1%%=*}

[Mount]
What=$(volume_image "$1")
Where=$path
Type=ext4
Options=loop

[Install]
WantedBy=local-fs.target
UNIT
  if ! cmp -s "$B/$unit" "/etc/systemd/system/$unit"; then
    cp "$B/$unit" "/etc/systemd/system/$unit"
    systemctl daemon-reload
  fi
  systemctl enable "$unit" >/dev/null 2>&1
  mountpoint -q "$path" && return 0
  install -d "$path"
  systemctl start "$unit" || fail "mount the volume ${1%%=*} at $path: journalctl -u $unit"
}

# cgroup_v1 VERSION: from 1.35 a kubelet does not start on cgroup v1 unless told,
# and kubeadm's system verification fails there. On a machine still on v1 a
# drop-in tells the kubelet, and the check kubeadm is to skip is printed (for
# ignorePreflightErrors).
CGROUP_V1_CONF=/etc/kubernetes/kubelet.conf.d/90-rlark-cgroup-v1.conf
cgroup_v1() {
  minor=$(echo "$1" | sed -E 's/^v1\.([0-9]+)\..*/\1/')
  [ "$(stat -fc %T /sys/fs/cgroup)" != cgroup2fs ] && [ "$minor" -ge 35 ] || return 0
  install -d "${CGROUP_V1_CONF%/*}"
  cat > "$CGROUP_V1_CONF" <<CONF
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
failCgroupV1: false
CONF
  echo SystemVerification
}

# kubelet_unit: the kubelet of the bundle as a service that reads drop-ins
# from /etc/kubernetes/kubelet.conf.d.
kubelet_unit() {
  install -d /etc/kubernetes/kubelet.conf.d /etc/systemd/system/kubelet.service.d
  kubelet_settings
  # Pods get the name servers the tunnel service keeps: the site's where
  # its network declares them (SiteNetwork, sites, dns), else the machine's
  # own. A robot's computer has none of its own to give.
  dns=/etc/kubernetes/kubelet.conf.d/15-rlark-dns.conf
  if [ ! -e $dns ]; then
    cat > $dns <<CONF
apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
resolvConf: /etc/rlark/station/resolv.conf
CONF
    changed=kubelet
  fi
  cat > "$B/kubelet.service" <<UNIT
[Unit]
Description=RLark kubelet
After=network-online.target containerd-fleet.service rlark-station-gateway.service
Wants=network-online.target rlark-station-gateway.service

[Service]
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
UNIT
  # How the kubelet starts is in a drop-in read last: a distribution's or an earlier installation's may set ExecStart.
  cat > "$B/zz-rlark.conf" <<UNIT
[Service]
Environment="KUBELET_KUBECONFIG_ARGS=--bootstrap-kubeconfig=/etc/kubernetes/bootstrap-kubelet.conf --kubeconfig=/etc/kubernetes/kubelet.conf"
Environment="KUBELET_CONFIG_ARGS=--config=/var/lib/kubelet/config.yaml --config-dir=/etc/kubernetes/kubelet.conf.d"
EnvironmentFile=-/var/lib/kubelet/kubeadm-flags.env
ExecStart=
ExecStart=/opt/rlark/bin/kubelet \$KUBELET_KUBECONFIG_ARGS \$KUBELET_CONFIG_ARGS \$KUBELET_KUBEADM_ARGS
UNIT
  if ! cmp -s "$B/kubelet.service" /etc/systemd/system/kubelet.service ||
    ! cmp -s "$B/zz-rlark.conf" /etc/systemd/system/kubelet.service.d/zz-rlark.conf; then
    cp "$B/kubelet.service" /etc/systemd/system/kubelet.service
    cp "$B/zz-rlark.conf" /etc/systemd/system/kubelet.service.d/zz-rlark.conf
    systemctl daemon-reload
    changed=kubelet
  fi
  systemctl enable kubelet >/dev/null 2>&1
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

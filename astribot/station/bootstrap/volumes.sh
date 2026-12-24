#!/bin/sh
# Moves the data of a node into its volumes (NODE_VOLUMES, lib-volumes.sh):
# the kubelet's (/var/lib/kubelet), its container runtime's, a site cache's.
# A node made before its volumes were declared holds that data on the
# machine's disk. The node is stopped while the data is copied, as for a
# reboot: the kubelet, and every container of its runtime; on a control
# plane the API with them. Its pods start again on it as after a reboot.
# node-volumes.sh runs it from a Job on the node (RLARK_DETACH: it ends that
# Job's own pod).
#   volumes.sh          the data into the volumes; what was there stays beside, PATH.before-volume
#   volumes.sh undo     back to the data as it was (what was written since into the volumes is lost)
#   volumes.sh confirm  PATH.before-volume removed
set -eu
. /var/lib/rlark/bootstrap/lib.sh
. "$B/lib-volumes.sh"
export PATH=/opt/rlark/bin:$PATH
NODE=${NODE_NAME:-$(hostname | tr '[:upper:]' '[:lower:]')}
SOCKET=$(kubelet_socket)
CTR=$(ctr_of "$SOCKET")
RUNTIME=$(ps -o unit= -p "$(socket_pid "$SOCKET")")
# Where a new volume is mounted while its data is copied in.
COPY=/var/lib/rlark/volumes/.copy
declared_volumes() { echo "$NODE_VOLUMES" | tr , ' '; }
annotate() { kubectl --kubeconfig /etc/kubernetes/kubelet.conf annotate node "$NODE" --overwrite "rlark.io/node-volumes=$1" >/dev/null 2>&1 || true; }
# The Job that started this has ended: the node says how it went.
trap '[ $? = 0 ] || annotate failed' EXIT

# stop: the kubelet, then every container of the runtime (a runtime that stops
# leaves its containers running), what pods had mounted, then the runtime.
stop() {
  systemctl stop kubelet
  for task in $("$CTR" -a "$SOCKET" -n k8s.io tasks ls -q); do
    "$CTR" -a "$SOCKET" -n k8s.io tasks delete --force "$task" >/dev/null 2>&1 || true
  done
  for volume in $(declared_volumes); do
    path=$(volume_path "$volume")
    findmnt -rn -o TARGET | grep "^$path/" | sort -r | xargs -r -n 1 umount -l
  done
  systemctl stop "$RUNTIME"
  stamp "node stopped: kubelet, ${RUNTIME%.service} and its containers"
}
# ready_since TIME: the node's kubelet has reported it Ready since TIME.
ready_since() {
  [ "$(kubectl --kubeconfig /etc/kubernetes/kubelet.conf get node "$NODE" -o jsonpath='{range .status.conditions[?(@.type=="Ready")]}{.status} {.lastHeartbeatTime}{end}' |
    awk -v since="$1" '$1 == "True" && $2 >= since')" ]
}
# start: the runtime and the kubelet, until the node reports Ready anew.
start() {
  since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  systemctl start "$RUNTIME" kubelet
  retry 150 2 "the node is not Ready 5 min after its kubelet started: journalctl -u kubelet" ready_since "$since"
  stamp "node Ready"
}

# back: each path that was moved holds its data as it was again; the volume
# and its copy go. The node is stopped.
back() {
  for volume in $(declared_volumes); do
    path=$(volume_path "$volume")
    [ -d "$path.before-volume" ] || continue
    systemctl disable --now "$(volume_unit "$volume")" >/dev/null 2>&1 || true
    rm -f "/etc/systemd/system/$(volume_unit "$volume")" "$(volume_image "$volume")"
    rmdir "$path" && mv "$path.before-volume" "$path"
    stamp "$path: the data as it was, on the machine's disk"
  done
  ! mountpoint -q "$COPY" || umount "$COPY"
  systemctl daemon-reload
}

undo() {
  stop
  back
  start
  annotate undone
}

confirm() {
  for volume in $(declared_volumes); do
    path=$(volume_path "$volume")
    mountpoint -q "$path" || fail "$path is not the volume ${volume%%=*}: nothing removed"
    [ ! -d "$path.before-volume" ] || { rm -rf "$path.before-volume"; stamp "$path.before-volume removed"; }
  done
}

# room: before anything is stopped, each volume takes what its path holds, with
# the 20 % reserved for future use, and the machine's disk has to fit the
# volumes. $moving is empty where every path is its volume already.
room() {
  need=0 moving=
  for volume in $(declared_volumes); do
    path=$(volume_path "$volume")
    mountpoint -q "$path" && continue
    moving=yes
    held=$(du -skx "$path" 2>/dev/null | cut -f1) held=${held:-0}
    size=$(($(volume_bytes "$volume") / 1024))
    [ $((held * 100)) -le $((size * 80)) ] ||
      fail "$path holds $(numfmt --to=iec $((held * 1024))): the volume ${volume%%=*} of $(volume_size "$volume") would be more than 80 % full"
    [ -e "$(volume_image "$volume")" ] || need=$((need + size))
  done
  avail=$(df -P -k /var/lib/rlark | awk 'NR == 2 {print $4}')
  [ $need -lt "$avail" ] ||
    fail "the machine's disk has $(numfmt --to=iec $((avail * 1024))) free, the volumes take $(numfmt --to=iec $((need * 1024)))"
}

# recover: a move that fails puts the node back as it was and starts it.
recover() {
  code=$?
  [ $code != 0 ] || return 0
  trap - EXIT
  echo "$(date +%T) the move failed; the node goes back to its data as it was" >&2
  back
  [ -z "$copying" ] || rm -f "$copying" "$copying.new"
  (start) || { annotate "failed; the node did not come back"; exit $code; }
  annotate "failed; back to the data as it was"
  exit $code
}

# fill VOLUME: made, filled with what its path holds, and mounted there in its
# place. $copying is the image this run is making, until it holds all the data.
fill() {
  path=$(volume_path "$1")
  [ -e "$(volume_image "$1")" ] || copying=$(volume_image "$1")
  volume_make "$1"
  install -d "$COPY"
  mount -o loop "$(volume_image "$1")" "$COPY"
  t0=$(date +%s)
  [ ! -d "$path" ] || cp -a "$path/." "$COPY/" || fail "copy $path into the volume ${1%%=*}"
  umount "$COPY"
  [ ! -d "$path" ] || mv "$path" "$path.before-volume"
  copying=
  volume_mount "$1"
  stamp "$path: $(du -sh "$path" | cut -f1) in the volume ${1%%=*}, copied in $(( $(date +%s) - t0 )) s"
}

move() {
  room
  [ -n "$moving" ] || { annotate "$NODE_VOLUMES"; echo "every path is its volume already: nothing to do"; return 0; }
  annotate moving
  copying=
  trap recover EXIT
  stop
  for volume in $(declared_volumes); do
    mountpoint -q "$(volume_path "$volume")" || fill "$volume"
  done
  start
  annotate "$NODE_VOLUMES"
  echo "Done. The data as it was stays beside each path (PATH.before-volume) until \"volumes confirm\"."
}

case ${1:-} in
undo) undo ;;
confirm) confirm ;;
*) move ;;
esac

#!/bin/sh
# The room a node needs on the machine's disk, and its volumes there (NODE_VOLUMES).
# Sourced after lib.sh by install.sh and control-plane.sh, with the steps the node volumes of
# RLark's addons are made by too: volume-image.sh and mount-unit.sh (lay-out-bundle.sh).

declared_volumes() { echo "${NODE_VOLUMES:-}" | tr , ' '; }
# mount_points_empty: a volume is mounted where nothing is, or over itself.
mount_points_empty() {
  local volume path
  for volume in $(declared_volumes); do
    path=${volume#*:}
    if ! mountpoint -q "$path" && [ -n "$(ls -A "$path" 2>/dev/null)" ]; then
      fail "$path holds data and is not the volume ${volume%%=*}: move that data away first, a volume" \
        "is mounted over an empty directory only"
    fi
  done
}
# new_volumes_kib: what the declared volumes that are not there yet will take.
new_volumes_kib() {
  local volume new_kib=0
  for volume in $(declared_volumes); do
    [ -e "$(volume_image "$volume")" ] || new_kib=$((new_kib + $(volume_bytes "$volume") / 1024))
  done
  echo $new_kib
}
# disk [MIN_FREE_PERCENT [MIN_FREE_GIB]]: /var/lib keeps MIN_FREE_PERCENT (20) free once the
# new volumes are made; where the kubelet and its runtime both have volumes it
# only has to fit them. MIN_FREE_GIB (0) are free now, however large the disk is.
disk() {
  local floor="${1:-20}" floor_gib="${2:-0}" size available mounted free
  if volume_at /var/lib/kubelet && volume_at /var/lib/containerd-fleet; then floor=0; fi
  mount_points_empty
  # Its size, what is available (KiB) and where it is mounted.
  read -r size available mounted <<DF
$(df -P -k /var/lib | awk 'NR == 2 {print $2, $4, $6}')
DF
  free=$(((available - $(new_volumes_kib)) * 100 / size))
  [ $free -ge $floor ] ||
    fail "the filesystem of /var/lib ($mounted) has $free % free${NODE_VOLUMES:+ once the node's volumes are made ($NODE_VOLUMES)}:" \
      "the installer requires at least $floor % free. Free space on it, or give the kubelet's data and its runtime" \
      "their own volumes (NODE_VOLUMES)"
  [ "$available" -ge $((floor_gib * 1024 * 1024)) ] || fail "/var/lib has less than $floor_gib GiB free: etcd and the images need them"
  if [ $floor != 0 ] && [ "$mounted" = "$(df -P /home | awk 'NR == 2 {print $6}')" ]; then
    stamp "note: /var/lib shares its filesystem ($mounted, $free % free) with /home: files written there also reduce the" \
      "disk space available to the node"
  fi
}
# volume_at PATH: NODE_VOLUMES declares a volume there.
volume_at() { echo ",${NODE_VOLUMES:-}," | grep -q ":$1,"; }

# volumes: the node's volumes, NODE_VOLUMES="NAME=SIZE:PATH,..." (SIZE as fallocate
# reads it: 80G), each a file /var/lib/rlark/volumes/NAME.img mounted at PATH now and on
# every boot (disk has refused a path that holds data of its own). A volume is never
# resized nor removed: a person's call. One in use is left as it is, its directory's mode too.
volumes() {
  local volume volume_name path image unit
  for volume in $(declared_volumes); do
    volume_name=${volume%%=*} path=${volume#*:} image=$(volume_image "$volume")
    declared_image "$volume_name" "$volume" "$image"
    unit=$(systemd-escape --path --suffix=mount "$path")
    if ! mountpoint -q "$path"; then
      install -d "$path"
    elif grep -sqxF "What=$image" "/etc/systemd/system/$unit" && systemctl is-enabled -q "$unit"; then
      continue
    fi
    mount_unit "RLark node volume $volume_name" "$image" "$path" loop ||
      fail "mount the volume $volume_name at $path: journalctl -u $unit"
  done
}
# declared_image NAME VOLUME IMAGE: the file IMAGE is there, of the size VOLUME declares.
declared_image() {
  if [ ! -e "$3" ]; then
    make_volume_image "$1" "$(volume_bytes "$2")" "$3" || fail "make the volume $1 in /var/lib/rlark/volumes"
    stamp "volume $1: $(volume_size "$2") in $3"
  elif [ "$(stat -c %s "$3")" != "$(volume_bytes "$2")" ]; then
    fail "the volume $1 is $(stat -c %s "$3" | numfmt --to=iec) on this machine, not the declared" \
      "$(volume_size "$2"): a volume is not resized"
  fi
}
# volumes_kept: the volumes the kubelet's data and its runtime's are in already,
# as NODE_VOLUMES names them: a machine that was a node before has them still.
volumes_kept() {
  local path image
  for path in /var/lib/kubelet /var/lib/containerd-fleet; do
    image=$(losetup -n -O BACK-FILE "$(findmnt -n -o SOURCE --mountpoint "$path")" 2>/dev/null) || continue
    case $image in /var/lib/rlark/volumes/*.img) echo "$(basename "$image" .img)=$(stat -c %s "$image"):$path" ;; esac
  done | paste -s -d , -
}
volume_size() { echo "${1#*=}" | cut -d: -f1; }
volume_bytes() { numfmt --from=iec "$(volume_size "$1")"; }
volume_image() { echo "/var/lib/rlark/volumes/${1%%=*}.img"; }

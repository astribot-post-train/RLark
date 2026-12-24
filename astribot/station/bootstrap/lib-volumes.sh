#!/bin/sh
# The room a node needs on the machine's disk, and its volumes there (NODE_VOLUMES).
# Sourced after lib.sh by install.sh and control-plane.sh, with the steps the node volumes of
# RLark's addons are made by too: volume-image.sh and mount-unit.sh (lay-out-bundle.sh).

declared_volumes() { echo "${NODE_VOLUMES:-}" | tr , ' '; }
# disk [MIN_FREE_PERCENT [MIN_FREE_GIB]]: /var/lib keeps MIN_FREE_PERCENT (20) free once the
# new volumes are made; where the kubelet and its runtime both have volumes it
# only has to fit them. MIN_FREE_GIB (0) are free now, however large the disk is.
disk() {
  new_kib=0 made=
  for volume in $(declared_volumes); do
    [ -e "$(volume_image "$volume")" ] || new_kib=$((new_kib + $(volume_bytes "$volume") / 1024))
    volume_path_is_free "$volume"
    made=" once the node's volumes are made ($NODE_VOLUMES)"
  done
  avail=$(df -P -k /var/lib | awk 'NR == 2 {print $4}')
  free=$(df -P -k /var/lib | awk -v new=$new_kib 'NR == 2 {print int(($4 - new) * 100 / $2)}')
  filesystem=$(df -P /var/lib | awk 'NR == 2 {print $6}')
  floor=${1:-20}
  if volume_at /var/lib/kubelet && volume_at /var/lib/containerd-fleet; then floor=0; fi
  [ "$free" -ge $floor ] ||
    fail "the filesystem of /var/lib ($filesystem) has $free % free$made: the installer requires at least $floor % free." \
      "Free space on it, or give the kubelet's data and its runtime their own volumes (NODE_VOLUMES)"
  [ "$avail" -ge $((${2:-0} * 1024 * 1024)) ] ||
    fail "/var/lib has less than $2 GiB free: etcd and the images need them"
  if [ $floor != 0 ] && [ "$filesystem" = "$(df -P /home | awk 'NR == 2 {print $6}')" ]; then
    stamp "note: /var/lib shares its filesystem ($filesystem, $free % free) with /home: files written there also reduce the" \
      "disk space available to the node"
  fi
}
# volume_path_is_free VOLUME: its path is empty, or the volume already.
volume_path_is_free() {
  path=$(volume_path "$1")
  mountpoint -q "$path" || [ -z "$(ls -A "$path" 2>/dev/null)" ] ||
    fail "$path holds data and is not the volume ${1%%=*}: move that data away first, a volume" \
      "is mounted over an empty directory only"
}
# volume_at PATH: NODE_VOLUMES declares a volume there.
volume_at() { echo ",${NODE_VOLUMES:-}," | grep -q ":$1,"; }

# volumes: the node's volumes, NODE_VOLUMES="NAME=SIZE:PATH,..." (SIZE as fallocate
# reads it: 80G), each a file /var/lib/rlark/volumes/NAME.img mounted at PATH now and on
# every boot (disk has refused a path that holds data of its own). A volume is never
# resized nor removed: a person's call.
volumes() {
  for volume in $(declared_volumes); do
    volume_make "$volume"
    path=$(volume_path "$volume")
    mount_unit "RLark node volume ${volume%%=*}" "$(volume_image "$volume")" "$path" loop ||
      fail "mount the volume ${volume%%=*} at $path: journalctl -u $(systemd-escape --path --suffix=mount "$path")"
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
volume_size() { echo "${1#*=}" | cut -d: -f1; }
volume_bytes() { numfmt --from=iec "$(volume_size "$1")"; }
volume_image() { echo "/var/lib/rlark/volumes/${1%%=*}.img"; }
volume_path() { echo "${1#*:}"; }
# volume_make VOLUME: its file with a filesystem, where there is none.
volume_make() {
  image=$(volume_image "$1")
  if [ -e "$image" ]; then
    [ "$(stat -c %s "$image")" = "$(volume_bytes "$1")" ] ||
      fail "the volume ${1%%=*} is $(stat -c %s "$image" | numfmt --to=iec) on this machine, not the declared" \
        "$(volume_size "$1"): a volume is not resized"
    return 0
  fi
  make_volume_image "${1%%=*}" "$(volume_bytes "$1")" "$image" || fail "make the volume ${1%%=*} in /var/lib/rlark/volumes"
  stamp "volume ${1%%=*}: $(volume_size "$1") in $image"
}

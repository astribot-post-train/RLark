#!/bin/sh
# The room a node needs on the machine's disk, and its volumes there (NODE_VOLUMES).
# Sourced after lib.sh by install.sh, control-plane.sh and volumes.sh.

declared_volumes() { echo "${NODE_VOLUMES:-}" | tr , ' '; }
# disk [MIN_FREE_PERCENT [MIN_FREE_GIB]]: /var/lib keeps MIN_FREE_PERCENT (20) free once the
# new volumes are made; where the kubelet and its runtime both have volumes it
# only has to fit them. MIN_FREE_GIB (0) are free now, however large the disk is.
disk() {
  need=0 made=
  for volume in $(declared_volumes); do
    [ -e "$(volume_image "$volume")" ] || need=$((need + $(volume_bytes "$volume") / 1024))
    volume_path_is_free "$volume"
    made=" once the node's volumes are made ($NODE_VOLUMES)"
  done
  avail=$(df -P -k /var/lib | awk 'NR == 2 {print $4}')
  free=$(df -P -k /var/lib | awk -v need=$need 'NR == 2 {print int(($4 - need) * 100 / $2)}')
  at=$(df -P /var/lib | awk 'NR == 2 {print $6}')
  floor=${1:-20}
  if volume_at /var/lib/kubelet && volume_at /var/lib/containerd-fleet; then floor=0; fi
  [ "$free" -ge $floor ] ||
    fail "the filesystem of /var/lib ($at) has $free % free$made: the installer requires at least $floor % free." \
      "Free space on it, or give the kubelet's data and its runtime their own volumes (NODE_VOLUMES)"
  [ "$avail" -ge $((${2:-0} * 1024 * 1024)) ] ||
    fail "/var/lib has less than $2 GiB free: etcd and the images need them"
  if [ $floor != 0 ] && [ "$at" = "$(df -P /home | awk 'NR == 2 {print $6}')" ]; then
    stamp "note: /var/lib shares its filesystem ($at, $free % free) with /home: files written there also reduce the" \
      "disk space available to the node"
  fi
}
# volume_path_is_free VOLUME: its path is empty, or the volume already.
volume_path_is_free() {
  path=$(volume_path "$1")
  mountpoint -q "$path" || [ -z "$(ls -A "$path" 2>/dev/null)" ] ||
    fail "$path holds data and is not the volume ${1%%=*}: the data of a node is moved into its volumes with" \
      "node-volumes.sh, the node stopped meanwhile"
}
# volume_at PATH: NODE_VOLUMES declares a volume there.
volume_at() { echo ",${NODE_VOLUMES:-}," | grep -q ":$1,"; }

# volumes: the node's volumes, NODE_VOLUMES="NAME=SIZE:PATH,..." (SIZE as fallocate
# reads it: 80G), each a file /var/lib/rlark/volumes/NAME.img mounted at PATH on
# every boot. Its blocks are taken when it is made, so what fills the machine's
# disk later does not fill it. A volume is never resized nor removed: a person's call.
volumes() {
  for volume in $(declared_volumes); do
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
volume_size() { echo "${1#*=}" | cut -d: -f1; }
volume_bytes() { numfmt --from=iec "$(volume_size "$1")"; }
volume_image() { echo "/var/lib/rlark/volumes/${1%%=*}.img"; }
volume_path() { echo "${1#*:}"; }
volume_unit() { systemd-escape --path --suffix=mount "$(volume_path "$1")"; }
# volume_make VOLUME: its file with a filesystem, where there is none.
volume_make() {
  image=$(volume_image "$1")
  if [ -e "$image" ]; then
    [ "$(stat -c %s "$image")" = "$(volume_bytes "$1")" ] ||
      fail "the volume ${1%%=*} is $(stat -c %s "$image" | numfmt --to=iec) on this machine, not the declared" \
        "$(volume_size "$1"): a volume is not resized"
    return 0
  fi
  install -d /var/lib/rlark/volumes
  fallocate -l "$(volume_bytes "$1")" "$image.new" || fail "make the volume ${1%%=*} in /var/lib/rlark/volumes"
  mkfs.ext4 -q -F -m 0 -L "${1%%=*}" "$image.new" || fail "make a filesystem in the volume ${1%%=*}"
  # Empty, as the directory it takes the place of: lost+found is made again
  # by e2fsck when it needs one.
  debugfs -w -R 'rmdir lost+found' "$image.new" >/dev/null 2>&1
  mv "$image.new" "$image"
  stamp "volume ${1%%=*}: $(volume_size "$1") in $image"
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
  if update_units "$unit"; then systemctl daemon-reload; fi
  systemctl enable "$unit" >/dev/null 2>&1
  mountpoint -q "$path" && return 0
  install -d "$path"
  systemctl start "$unit" || fail "mount the volume ${1%%=*} at $path: journalctl -u $unit"
}

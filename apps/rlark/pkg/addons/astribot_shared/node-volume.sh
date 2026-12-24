# NAME SIZE PATH: the node volume NAME of SIZE at PATH, as the installer makes a node's volumes (bootstrap/lib.sh,
# volume_make and volume_mount): a file of fixed size with an ext4 filesystem in /var/lib/rlark/volumes, mounted by
# systemd now and on every boot. Run in the node's own namespaces. A PATH that is a mount already is a volume of its
# own as it is; a volume once made keeps its size.
set -eu
name=$1 size=$2 path=$3
volumes=/var/lib/rlark/volumes
image=$volumes/$name.img

fail() { echo "$*"; exit 1; }

make_image() {
  install -d "$volumes"
  fallocate -l "$bytes" "$image.new" || {
    rm -f "$image.new"
    fail "no room for $size in $volumes: $(df -h --output=avail "$volumes" | tail -1) free"
  }
  mkfs.ext4 -q -F -m 0 -L "$name" "$image.new"
  debugfs -w -R 'rmdir lost+found' "$image.new" >/dev/null 2>&1 || true
  mv "$image.new" "$image"
  echo "volume $name: $size in $image"
}

mount_image() {
  unit=$(systemd-escape --path --suffix=mount "$path")
  cat > "/etc/systemd/system/$unit" <<UNIT
[Unit]
Description=RLark node volume $name

[Mount]
What=$image
Where=$path
Type=ext4
Options=loop

[Install]
WantedBy=local-fs.target
UNIT
  systemctl daemon-reload
  systemctl enable "$unit" >/dev/null 2>&1
  install -d "$path"
  systemctl start "$unit"
  echo "$path: volume $name mounted"
}

if mountpoint -q "$path"; then echo "$path: a volume of its own"; exit 0; fi
[ -z "$(ls -A "$path" 2>/dev/null)" ] || fail "$path holds data on the node's disk: move it into a volume first (node-volumes.sh)"
bytes=$(numfmt --from=iec "$size")
if [ -e "$image" ]; then
  made=$(stat -c %s "$image")
  [ "$made" = "$bytes" ] || fail "the volume $name is $(echo "$made" | numfmt --to=iec), not $size: a volume is not resized"
else
  make_image
fi
mount_image

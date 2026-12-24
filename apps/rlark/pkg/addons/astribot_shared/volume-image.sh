# make_volume_image NAME BYTES IMAGE: the file IMAGE with an ext4 filesystem named NAME. Its blocks are taken now, so what
# fills the disk later does not fill the volume. False if the disk has no room for it.
make_volume_image() {
  install -d "${3%/*}"
  fallocate -l "$2" "$3.new" || { rm -f "$3.new"; return 1; }
  mkfs.ext4 -q -F -m 0 -L "$1" "$3.new" || fail "make a filesystem in the volume $1"
  # Empty, as the directory it takes the place of: lost+found is made again by e2fsck when it needs one.
  debugfs -w -R 'rmdir lost+found' "$3.new" >/dev/null 2>&1 || true
  mv "$3.new" "$3"
}

# make_volume_image NAME SIZE: the file of the node volume NAME, /var/lib/rlark/volumes/NAME.img, where there is none:
# of SIZE (as fallocate reads it), its blocks taken at once, with an empty ext4 filesystem. One that is there keeps its
# size, which SIZE must be. The caller has the functions fail and stamp.
make_volume_image() {
  image=/var/lib/rlark/volumes/$1.img
  bytes=$(numfmt --from=iec "$2")
  if [ -e "$image" ]; then
    [ "$(stat -c %s "$image")" = "$bytes" ] ||
      fail "the volume $1 is $(stat -c %s "$image" | numfmt --to=iec) on this machine, not the declared $2:" \
        "a volume is not resized"
    return 0
  fi
  install -d "${image%/*}"
  fallocate -l "$bytes" "$image.new" || {
    rm -f "$image.new"
    fail "make the volume $1 of $2 in ${image%/*}: $(df -h --output=avail "${image%/*}" | tail -1) free"
  }
  mkfs.ext4 -q -F -m 0 -L "$1" "$image.new" || fail "make a filesystem in the volume $1"
  # Empty, as the directory it takes the place of: lost+found is made again by e2fsck when it needs one.
  debugfs -w -R 'rmdir lost+found' "$image.new" >/dev/null 2>&1 || true
  mv "$image.new" "$image"
  stamp "volume $1: $2 in $image"
}

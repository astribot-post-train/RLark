# SIZE PATH: the node volume of SIZE at PATH, named after its directory, made and mounted as the installer does a node's
# volumes. Run in the node's own namespaces. A PATH that mounts another disk already is a volume of its own as it is.
size=$1 path=$2
name=$(basename "$path")
stamp() { echo "$*"; }
fail() { echo "$*"; exit 1; }

if mountpoint -q "$path"; then
  [ "$(stat -c %d "$path")" != "$(stat -c %d /var/lib)" ] ||
    fail "$path is not a volume of its own: what is mounted there is on the node's disk"
  echo "$path: a volume of its own"
  exit 0
fi
[ -z "$(ls -A "$path" 2>/dev/null)" ] || fail "$path holds data on the node's disk: move that data away first, a volume is mounted over an empty directory only"
make_volume_image "$name" "$size"
mount_unit "RLark node volume $name" "$image" "$path" loop
echo "$path: volume $name mounted"

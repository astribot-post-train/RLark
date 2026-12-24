# SIZE PATH: the node volume of SIZE at PATH, named after its directory, made and mounted as the installer does a node's
# volumes. Run in the node's own namespaces. A PATH that is a mount already is a volume of its own as it is.
size=$1 path=$2
name=$(basename "$path")
stamp() { echo "$*"; }
fail() { echo "$*"; exit 1; }

if mountpoint -q "$path"; then echo "$path: a volume of its own"; exit 0; fi
[ -z "$(ls -A "$path" 2>/dev/null)" ] || fail "$path holds data on the node's disk: move it into a volume first (node-volumes.sh)"
make_volume_image "$name" "$size"
mount_unit "RLark node volume $name" "$image" "$path" loop
echo "$path: volume $name mounted"

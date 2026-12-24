# DIRECTORY: refuses one on the disk the node itself runs on, as node-volume.sh does, but with no privilege: this
# container sees it at /var/lib/registry and its parent at /run/parent.
device=$(stat -c %d /var/lib/registry)
if [ "$device" = "$(stat -c %d /run/parent)" ]; then
  echo "$1 is not a volume of its own (device $device, same as its parent); declare it as a node volume"
  exit 1
fi

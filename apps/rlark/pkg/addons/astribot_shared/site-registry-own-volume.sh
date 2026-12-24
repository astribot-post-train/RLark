# DIRECTORY: ends in an error unless the node's DIRECTORY, mounted here at /var/lib/registry, is a volume of its own
# (a node volume): on another device than its parent, mounted at /run/parent.
directory=$1
device_at() { awk -v path="$1" '$5 == path {print $3}' /proc/self/mountinfo; }
device=$(device_at /var/lib/registry)
if [ -z "$device" ] || [ "$device" = "$(device_at /run/parent)" ]; then
  echo "$directory is not a volume of its own (device $device, same as its parent); declare it as a node volume"
  exit 1
fi

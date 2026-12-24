# DIRECTORY: ends in an error unless the node's DIRECTORY, mounted here at /var/lib/registry, is a volume of its own
# (a node volume): on another device than its parent, mounted at /run/parent.
device=$(stat -c %d /var/lib/registry)
if [ "$device" = "$(stat -c %d /run/parent)" ]; then
  echo "$1 is not a volume of its own (device $device, same as its parent); declare it as a node volume"
  exit 1
fi

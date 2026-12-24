# GROUP SIZE: the workspace's logical volume in the volume group GROUP, made where it is not yet and mounted by the
# node's systemd. Run in the node's own namespaces.
group=$1 size=$2 path=/var/lib/rlark/shared_workspace
device=/dev/$group/shared_workspace
[ -e "$device" ] || lvcreate -y -L "$size" -n shared_workspace "$group"
blkid "$device" > /dev/null || mkfs.ext4 -q -m 0 -L shared_ws "$device"
install -d "$path"
mount_unit "RLark shared workspace" "$device" "$path" nosuid,nodev
chown 1000:1000 "$path"

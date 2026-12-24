# GROUP SIZE: the workspace's logical volume in the volume group GROUP, made where it is not yet and mounted by the
# node's systemd. Run in the node's own namespaces.
group=$1 size=$2 path=/var/lib/rlark/shared_workspace
device=/dev/$group/shared_workspace
unit=var-lib-rlark-shared_workspace.mount
[ -e "$device" ] || lvcreate -y -L "$size" -n shared_workspace "$group"
blkid "$device" > /dev/null || mkfs.ext4 -q -m 0 -L shared_ws "$device"
cat > "/etc/systemd/system/$unit" <<UNIT
[Unit]
Description=RLark shared workspace

[Mount]
What=$device
Where=$path
Type=ext4
Options=nosuid,nodev

[Install]
WantedBy=local-fs.target
UNIT
systemctl daemon-reload
systemctl enable -q "$unit"
install -d "$path"
systemctl start "$unit"
chown 1000:1000 "$path"

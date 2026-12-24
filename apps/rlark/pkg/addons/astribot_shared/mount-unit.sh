# mount_unit DESCRIPTION WHAT WHERE OPTIONS: the ext4 filesystem WHAT mounted at WHERE by the node's systemd, now and on
# every boot. Where it is mounted already, the root of the filesystem keeps its mode. False if a step failed.
mount_unit() {
  unit=$(systemd-escape --path --suffix=mount "$3")
  cat > "/etc/systemd/system/$unit" <<UNIT || return
[Unit]
Description=$1

[Mount]
What=$2
Where=$3
Type=ext4
Options=$4

[Install]
WantedBy=local-fs.target
UNIT
  systemctl daemon-reload && systemctl enable -q "$unit" || return
  mountpoint -q "$3" || { install -d "$3" && systemctl start "$unit"; }
}

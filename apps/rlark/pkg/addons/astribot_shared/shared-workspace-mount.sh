h() { nsenter -t 1 -m -n -- /usr/bin/env "$@"; }
log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*"; }
mounted() { grep -q " $MOUNT_PATH cifs " /proc/1/mounts; }
# The kernel's cifs without mount.cifs (-i), which a workstation may not have. Every file is the person's
# here, whoever wrote it. nobrl: SMB's byte-range locks are mandatory and break SQLite. The empty
# directory beneath is read-only, so nothing is written there while the workspace is away.
attach() {
  for account in $ACCOUNTS; do h id "$account" > /dev/null 2>&1 && break; done
  owner="uid=$(h id -u "$account"),gid=$(h id -g "$account"),forceuid,forcegid"
  h install -d -m 555 "$MOUNT_PATH" &&
    h mount -i -t cifs "//$ADDRESS/shared_workspace" "$MOUNT_PATH" -o "ip=$ADDRESS,sec=none,vers=3.1.1,$owner,file_mode=0775,dir_mode=0775,mfsymlinks,nobrl,nosuid,nodev,echo_interval=15" &&
    log "$MOUNT_PATH mounted for $account"
}
trap 'mounted && h umount -l "$MOUNT_PATH"; log "$MOUNT_PATH unmounted"; exit 0' TERM INT
while :; do
  if { mounted || attach; } && timeout 60 nsenter -t 1 -m -- /usr/bin/env stat -f "$MOUNT_PATH" > /dev/null; then
    touch /tmp/answers
  else
    rm -f /tmp/answers
    log "$MOUNT_PATH does not answer, tried again in 30 s"
  fi
  sleep 30 & wait $!
done

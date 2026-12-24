# What a making and a join share on their machine. A host is held by one attempt at a time: $marker names the attempt
# ($owner), and is read and written under its lock. host_unused, which tells a host that holds no installation, is the
# script's own (provision-host.sh, join-host.sh).

# refuse REASON MESSAGE: the Gateway goes on from the reason (hasHostReason), a person from the message.
refuse() {
  printf '%s\n' "reason=$1" "$2" >&2
  exit 1
}

# lock_host: held until the script ends or unlocks fd 8.
lock_host() {
  install -d /var/lib/rlark
  exec 8>"$marker.lock"
  flock -x 8
}

write_marker() {
  (umask 077; printf '%s\n' "$1" > "$marker")
}

# claim_host makes the attempt the host's owner, if the host is its already or holds no installation.
claim_host() {
  test -n "$owner"
  lock_host
  if [ -e "$marker" ]; then
    saved=$(cat "$marker")
    [ "$saved" != "$owner" ] || return 0
    host_unused || refuse installation_artifacts 'host belongs to another attempt and still has installation artifacts'
    rm -f "$marker.cluster" "$marker.node" "$marker.identity"
  else
    host_unused || refuse installation_artifacts 'host has installation artifacts without a matching ownership record'
  fi
  write_marker "$owner"
}

# verify_owner ends a clear that has been done, and refuses a host another attempt holds.
verify_owner() {
  if [ -f "$marker" ] && [ "$(cat "$marker")" = "cleared-$owner" ]; then
    echo cleared=yes
    exit 0
  fi
  if [ ! -f "$marker" ] || [ "$(cat "$marker")" != "$owner" ]; then
    refuse ownership_missing 'host has no matching ownership record'
  fi
}

# begin_clear takes the lock and checks the owner. An attempt can fail before it claims the host: with nothing on it,
# its clear is done.
begin_clear() {
  lock_host
  if [ ! -e "$marker" ] && host_unused; then
    echo cleared=yes
    exit 0
  fi
  verify_owner
}

# finish_clear takes the tunnel away; its key and the installer stay, so that an attempt that starts over finds the
# same machine.
finish_clear() {
  systemctl disable --now rlark-station-gateway >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/rlark-station-gateway.service /etc/rlark/station/bootstrap.json /var/lib/station/wg/last-applied.json
  ip link del st-wg0 2>/dev/null || true
  systemctl daemon-reload
  rm -f "$marker.cluster"
  printf 'cleared-%s\n' "$owner" > "$marker"
  echo cleared=yes
}

# start_tunnel starts the machine's tunnel from the declared document (stdin). One left from an earlier member of the
# machine runs on the documents computed for that member (its address too), the agent's and station-gateway's copy
# beside its key, which it prefers to the declared one, and its interface keeps that address beside a new one: they go,
# and the tunnel starts again. The stage runs before the cluster's own network agent writes one.
start_tunnel() {
  umask 077
  cat > /etc/rlark/station/bootstrap.json
  rm -f /run/station-network/config.json /var/lib/station/wg/last-applied.json
  ! systemctl is-active -q rlark-station-gateway || systemctl stop rlark-station-gateway
  ! ip link show st-wg0 >/dev/null 2>&1 || ip link del st-wg0
  "$bootstrap/station-bootstrap" tunnel 2>&1
}

OPERATOR=" rlark-operator:"
h() { nsenter -t 1 -m -- /usr/bin/env "$@"; }
log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*"; }
# The account's own lines of the file $1, then the page's.
composed() {
  h grep -v "$OPERATOR" "$1" 2> /dev/null
  [ -z "$want" ] || echo "$want"
}
# replace FILE ACCOUNT GROUP: stdin in FILE's place at once, the account's own.
replace() {
  h sh -c 'cat > "$1.rlark" && chown "$2:$3" "$1.rlark" && chmod 600 "$1.rlark" && mv "$1.rlark" "$1"' - "$@"
}
place() {
  want=$(sort /ssh-keys/authorized_keys 2> /dev/null)
  for name in $ACCOUNTS; do
    home=$(h getent passwd "$name" | cut -d: -f6)
    [ -n "$home" ] || continue
    file=$home/.ssh/authorized_keys
    [ "$(h grep -h "$OPERATOR" "$file" 2> /dev/null | sort)" = "$want" ] && continue
    group=$(h id -gn "$name")
    h install -d -m 700 -o "$name" -g "$group" "$home/.ssh" || return 1
    composed "$file" | replace "$file" "$name" "$group" || return 1
    log "$name: $(echo "$want" | grep -c "$OPERATOR") people's keys"
  done
}
while :; do
  # At boot the tunnel address may come after sshd, which then cannot listen and stays down.
  [ "$SSHD" = keep ] || h systemctl is-active -q ssh || { log "ssh was down, restarted"; h systemctl restart ssh; }
  if place; then touch /tmp/placed; else rm -f /tmp/placed; log "not placed, tried again in 30 s"; fi
  sleep 30 & wait $!
done

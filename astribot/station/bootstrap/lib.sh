# What the scripts of the bundle do the same way: what they say and wait for, and how they put
# a file on the machine. The parts of making a node are beside this file (lib-*.sh).
# Sourced, not run.
B=/var/lib/rlark/bootstrap
# What the last step that wrote something on the machine is called; empty while nothing was changed.
changed=
started=$(date +%s)
stamp() { echo "$(date +%T) +$(( $(date +%s) - started ))s $*"; }
fail() { echo "$(date +%T) FAILED: $*" >&2; exit 1; }
# wait_for TRIES SECONDS COMMAND...: COMMAND, quiet, until it succeeds, at most
# TRIES tries SECONDS apart; false if it never did.
wait_for() {
  local left="$1" pause="$2"; shift 2
  until "$@" >/dev/null 2>&1; do
    left=$((left - 1)); [ $left -gt 0 ] || return 1; sleep "$pause"
  done
}
# retry TRIES SECONDS FAILURE COMMAND...: wait_for, and the run fails with FAILURE.
retry() {
  local tries="$1" pause="$2" failure="$3"; shift 3
  wait_for "$tries" "$pause" "$@" || fail "$failure"
}
# logged LOG FAILURE COMMAND...: COMMAND with its output in LOG; when it fails, the
# end of LOG is shown and the run fails with FAILURE.
logged() {
  local log="$1" failure="$2"; shift 2
  "$@" > "$log" 2>&1 || { tail -25 "$log" >&2; fail "$failure"; }
}
# update_units UNIT...: systemd has each UNIT (a file under /etc/systemd/system) as it is
# written in the bundle's directory; true if one had to be written.
update_units() {
  local file updated=1
  for file in "$@"; do
    if cmp -s "$B/${file##*/}" "/etc/systemd/system/$file"; then continue; fi
    cp "$B/${file##*/}" "/etc/systemd/system/$file" || fail "write /etc/systemd/system/$file"
    updated=0
  done
  return $updated
}
# replace_binary SRC DST: atomically install SRC over DST so a running binary is not overwritten in place.
replace_binary() { install -m 755 "$1" "$2.new" && mv "$2.new" "$2"; }
# install_programs: the bundle's programs and the CNI plugins, on the machine.
install_programs() {
  local binary
  install -d /opt/rlark/bin /opt/cni/bin
  for binary in "$B"/bin/*; do
    if ! cmp -s "$binary" "/opt/rlark/bin/${binary##*/}"; then
      install -m 755 "$binary" /opt/rlark/bin/
      changed=binaries
    fi
  done
  cp -n "$B"/cni/* /opt/cni/bin/
}

# ports_closed PORT...: no process listens on any of the TCP ports.
ports_closed() { local port; for port in "$@"; do [ -z "$(ss -Hltn "sport = :$port")" ] || return 1; done; }

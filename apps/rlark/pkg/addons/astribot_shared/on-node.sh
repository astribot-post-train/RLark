# h COMMAND...: the node's own COMMAND, in its mount and network namespaces, by /usr/bin/env: busybox would run its own
# applet of that name.
h() { nsenter -t 1 -m -n -- /usr/bin/env "$@"; }
log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*"; }
# keep SECONDS COMMAND: COMMAND now and every SECONDS. The Pod is ready (/tmp/ready) while the last time succeeded.
keep() {
  while :; do
    if "$2"; then touch /tmp/ready; else rm -f /tmp/ready; fi
    sleep "$1" & wait $!
  done
}

# h COMMAND...: the node's own COMMAND, in its mount and network namespaces, by /usr/bin/env: busybox would run its own
# applet of that name.
h() { nsenter -t 1 -m -n -- /usr/bin/env "$@"; }
log() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*"; }

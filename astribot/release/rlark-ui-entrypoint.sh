#!/bin/sh
# RLARK_WEB_BASE selects the console namespace. Empty and "/" keep the
# internal entry at the host root. "/rlark" is the public prefix.
set -eu
base="${RLARK_WEB_BASE:-}"
case "$base" in
  "" | "/")
    exec /docker-entrypoint.sh "$@"
    ;;
  /rlark | /rlark/)
    mkdir -p /etc/nginx/templates
    cp /etc/nginx/rlark-web-base.conf.template /etc/nginx/templates/default.conf.template
    exec /docker-entrypoint.sh "$@"
    ;;
  *)
    echo "RLARK_WEB_BASE must be empty or /rlark" >&2
    exit 1
    ;;
esac

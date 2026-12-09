#!/bin/sh
# Load the VPN-facing server alongside the internal server in one Nginx process.
set -eu
mkdir -p /etc/nginx/templates
cp /etc/nginx/rlark-public-maps.conf.template /etc/nginx/templates/00-rlark-public-maps.conf.template
cp /etc/nginx/rlark-public-server.conf.template /etc/nginx/templates/99-rlark-public-server.conf.template
exec /docker-entrypoint.sh "$@"

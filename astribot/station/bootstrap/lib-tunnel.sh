#!/bin/sh
# The site tunnel of this machine, on the interface TUNNEL_INTERFACE, and the address
# it gives a node. Sourced after lib.sh by install.sh, control-plane.sh, tunnel.sh and upgrade.sh.

# node_address HOST: the address this machine registers its node with, the one
# it reaches its cluster's API (HOST) from: its LAN or VPC address where the API
# is there, its tunnel address where the API is a name of the tunnel. A node known
# by another address than its peers' answers them from where they do not expect it.
node_address() {
  target=$(getent ahostsv4 "$1" | awk 'NR == 1 {print $1}')
  [ -n "$target" ] ||
    fail "this machine cannot resolve $1, the name of its cluster's control plane: it is not among the names its site" \
      "network gave it (SiteNetwork, names)"
  ip -4 route get "$target" | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -1
}

# tunnel_ip: the addresses the tunnel interface holds now.
tunnel_ip() { ip -4 -o addr show dev "$TUNNEL_INTERFACE" 2>/dev/null | awk '{print $4}' | cut -d/ -f1; }

# tunnel_address: this machine's address in the site tunnel: the one a code admitted
# it with, else the interface's, or the one its document gives it.
tunnel_address() {
  if [ -n "${TUNNEL_ADDRESS:-}" ]; then
    echo "$TUNNEL_ADDRESS"
    return
  fi
  tunnel_ip | grep . && return 0
  for document in /var/lib/station/wg/last-applied.json /etc/rlark/station/bootstrap.json; do
    [ -s "$document" ] || continue
    "$B/station-bootstrap" document-address "$document" | grep . && return 0
  done
}
# tunnel_document: the document the machine's tunnel runs on: the one of the code that
# admitted it, else the first there is (station-gateway's order).
tunnel_document() {
  if [ -n "${TUNNEL_ADDRESS:-}" ]; then
    echo /etc/rlark/station/bootstrap.json
    return
  fi
  for document in /run/station-network/config.json /var/lib/station/wg/last-applied.json /etc/rlark/station/bootstrap.json; do
    if [ -s "$document" ]; then
      echo "$document"
      return
    fi
  done
}
# named_elsewhere NAME ADDRESS: the address the site network gives the control plane's NAME,
# if it is not ADDRESS, this machine's. The other nodes find the control plane by it: the
# name may be missing there still, as it is without a document, not be elsewhere.
named_elsewhere() {
  named=$("$B/station-bootstrap" document-name "$(tunnel_document)" "$1") || return 0
  [ "$named" = "$2" ] || echo "$named"
}

# tunnel_of_before ADDRESS: what an earlier membership left goes, for a machine a code
# has just admitted at ADDRESS. The documents its agent stored are older than the code's
# and would be preferred to it: the machine would look for its control plane where it no
# longer is. An interface under another address would be kept: station-gateway never moves
# one, and the join would go on over the old tunnel, at an address the site no longer gives.
tunnel_of_before() {
  rm -f /run/station-network/config.json /var/lib/station/wg/last-applied.json
  before=$(tunnel_ip | head -1)
  [ -n "$before" ] && [ "$before" != "$1" ] || return 0
  systemctl stop rlark-station-gateway 2>/dev/null || true
  ip link del "$TUNNEL_INTERFACE" || fail "the tunnel interface $TUNNEL_INTERFACE of an earlier join ($before) cannot be removed"
  stamp "the tunnel interface of an earlier join ($before) is removed: this join's address is $1"
}

# tunnel_service: the site tunnel as a host service, started before the kubelet
# on every boot, on the agent's configuration once the node has enrolled and the
# administrator's document until then. It keeps the site's names in /etc/hosts and
# its name servers in /etc/rlark/station/resolv.conf. One running as written is left alone.
tunnel_service() {
  install -d /etc/rlark/station
  # The shell joins the lines of ExecStart: in the unit it is one, as the container node, which reads units line by
  # line, needs it.
  cat > "$B/rlark-station-gateway.service" <<UNIT
[Unit]
Description=RLark site-node tunnel
After=network-online.target
Wants=network-online.target
Before=kubelet.service

[Service]
ExecStartPre=/bin/sh -c 'mkdir -p /run/station-network /run/station-observation && chown 65532 /run/station-network'
ExecStart=/opt/rlark/bin/station-gateway --config /etc/rlark/station/bootstrap.json \
--computed-config /run/station-network/config.json --identity-file /run/station-observation/identity.json \
--observation-file /run/station-observation/wireguard.json --prune-routes --hosts-file /etc/hosts \
--resolv-file /etc/rlark/station/resolv.conf
ExecStartPost=/bin/sh -c 'for i in \$(seq 100); do ip -4 addr show dev $TUNNEL_INTERFACE 2>/dev/null | grep -q inet && exit 0; sleep 0.2; done; exit 1'
Restart=always
RestartSec=2

[Install]
WantedBy=multi-user.target
UNIT
  if ! update_units rlark-station-gateway.service &&
    systemctl is-enabled rlark-station-gateway >/dev/null 2>&1 &&
    systemctl is-active rlark-station-gateway >/dev/null 2>&1; then
    return 0
  fi
  systemctl daemon-reload
  systemctl enable rlark-station-gateway >/dev/null 2>&1
  systemctl restart rlark-station-gateway || fail "the tunnel service did not start: journalctl -u rlark-station-gateway"
  # Its first pass also writes the names and the name servers, which the next steps read.
  wait_for 100 0.2 test -e /etc/rlark/station/resolv.conf || true
  changed=tunnel
}

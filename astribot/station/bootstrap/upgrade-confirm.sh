#!/bin/sh
# upgrade.sh, PHASE=confirm: the watchdog disarmed, and the bundle's settings on the node. Sourced by upgrade.sh.

phase_confirm() {
  [ "$from" = "$KUBE_VERSION" ] || fail "the node runs $from, not $KUBE_VERSION: $(cat "$WATCH/restored" 2>/dev/null)"
  disarm
  stamp "watchdog removed: the node stays on $KUBE_VERSION"
  renew_tunnel_service
  # The kubelet's settings of this bundle, on a node the installer made.
  if [ -e $KUBELET_CONF_D/10-rlark.conf ]; then
    kubelet_changed=
    kubelet_settings
    if [ -n "$kubelet_changed" ]; then systemctl restart kubelet; fi
    stamp "the kubelet has this bundle's settings"
  fi
  # The bundle is this one now, the site settings are the ones the node was installed from.
  annotate_install "$node" "rlark.io/node-install-spec=$(install_spec "$(cat /etc/rlark/node-install 2>/dev/null)")" \
    rlark.io/node-install-state=ok
}

# renew_tunnel_service: a node whose tunnel is a host service gets the bundle's
# station-gateway and its unit. The program is station-agent-host's to keep after that,
# at its image's version; the unit is nobody else's. The interface stays up across the restart.
renew_tunnel_service() {
  systemctl is-enabled rlark-station-gateway >/dev/null 2>&1 || return 0
  ! cmp -s "$B/bin/station-gateway" /opt/rlark/bin/station-gateway || return 0
  TUNNEL_INTERFACE=$("$B/station-bootstrap" document-interface "$(tunnel_document)")
  install -m 755 "$B/bin/station-gateway" /opt/rlark/bin/station-gateway
  changed=
  tunnel_service
  [ "$changed" = tunnel ] || systemctl restart rlark-station-gateway
  stamp "the tunnel service runs the station-gateway of this bundle"
}

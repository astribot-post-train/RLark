# How the machine reaches Station API ($station_host:$station_port).

# tunnel_status prints the tunnel's own status as one value.
tunnel_status() {
  /opt/rlark/bin/station-gateway --config /etc/rlark/station/bootstrap.json --status 2>/dev/null | sed 's/^/status=/'
}

# probe_reach says whether the machine opens a TCP connection to Station API. A bash socket, not curl: a machine may have
# no curl, or a proxy in its environment that would carry the request elsewhere.
probe_reach() {
  if timeout 10 bash -c "exec 3<>/dev/tcp/$station_host/$station_port" 2>/dev/null; then
    echo reached=yes
  else
    echo reached=no
  fi
}

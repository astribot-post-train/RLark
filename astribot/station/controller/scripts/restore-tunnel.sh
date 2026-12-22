# Puts the tunnel document the node was enrolled with (on stdin) back on the
# machine; the tunnel restarts only when it changed.
set -eu
install -d -m 0700 /run/station-network
cat > /run/station-network/config.json.new
if cmp -s /run/station-network/config.json.new /run/station-network/config.json; then
  rm -f /run/station-network/config.json.new
else
  mv /run/station-network/config.json.new /run/station-network/config.json
  systemctl restart rlark-station-gateway
fi

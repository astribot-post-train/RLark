# Reads what the stages need to know of the machine; it changes nothing but loading the wireguard module and installing
# curl, which the join line and the installer's download use (a minimal Ubuntu has none), as a public join does.
set -u
command -v curl >/dev/null || { apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -qy curl; } >/dev/null 2>&1
command -v curl >/dev/null && echo curl=yes
echo "hostname=$(hostname | tr '[:upper:]' '[:lower:]')"
. /etc/os-release && echo "os=$PRETTY_NAME"
echo "kernel=$(uname -r)"
[ -d /run/systemd/system ] && echo systemd=yes
command -v tar >/dev/null && echo tar=yes
modprobe wireguard 2>/dev/null && echo wireguard=yes
# nvidia-smi says on its standard output too that the driver does not answer.
if command -v nvidia-smi >/dev/null; then
  if models=$(nvidia-smi --query-gpu=name --format=csv,noheader); then
    [ -z "$models" ] || echo "$models" | sed 's/^/gpu=/'
  else
    echo "gpufault=nvidia-smi failed: $(echo "$models" | head -n 1)"
  fi
fi
echo "diskfree=$(df -B1 --output=avail /var/lib | tail -1 | tr -d ' ')"
dev=$(ip -4 route show default | awk '{for (i = 1; i < NF; i++) if ($i == "dev") {print $(i + 1); exit}}')
[ -n "$dev" ] && ip -4 -o addr show dev "$dev" | awk '{split($4, a, "/"); print "address=" a[1]; exit}'
ip -4 route show | awk '$1 != "default" {print "route=" $1}'
ip -4 -o addr show | awk '{print "route=" $4}'
echo "bundle=$(cat "$bootstrap/bundle.sha256" 2>/dev/null)"
if [ -s /var/lib/station/wg/private.key ] && [ -x /opt/rlark/bin/station-gateway ]; then echo "publickey=$(/opt/rlark/bin/station-gateway --public-key)"; fi

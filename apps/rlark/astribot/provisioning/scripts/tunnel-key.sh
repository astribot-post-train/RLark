# Makes the machine's tunnel key from the installer it holds, which never leaves it. It prints the CA of the site registry
# ($registry) the installer trusts, which the cluster's registry Addons are given.
set -eu
install -d /opt/rlark/bin /etc/rlark/station
install -m 755 "$bootstrap/bin/station-gateway" /opt/rlark/bin/
echo "publickey=$(/opt/rlark/bin/station-gateway --public-key)"
echo "ca=$(base64 -w0 "$bootstrap/certs.d/$registry/ca.crt")"

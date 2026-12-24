# Prints the public half of the WireGuard key the machine keeps; fails without one.
key=/var/lib/station/wg/private.key
test -s $key && /opt/rlark/bin/station-gateway --key $key --public-key

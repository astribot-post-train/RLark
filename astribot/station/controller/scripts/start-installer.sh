# Starts the installer on all of the bundle the machine was sent: a run that
# ended deleted the images it imported, and a machine joins again with them.
# The code stays in a file only root reads until the installer has started.
set -eu
B=/var/lib/rlark/bootstrap
tar -xf $B/installer.tar -C $B
rm -f $B/install.result $B/install.log
printf '%s' "$OPERATION" > $B/operation
printf '%s\n' "$STATION_API_CA" > $B/station-api-ca.crt
umask 077
cat > /run/rlark-node-install.env <<RLARK_ENV
RLARK_SERVER=$RLARK_SERVER
RLARK_CODE=$RLARK_CODE
RLARK_CA_FILE=$B/station-api-ca.crt
RLARK_HOLDER=$RLARK_HOLDER
RLARK_ENV
systemd-run --unit rlark-node-install --collect --quiet -p Nice=19 -p IOSchedulingClass=idle -p EnvironmentFile=/run/rlark-node-install.env \
  /bin/sh -c "rm -f /run/rlark-node-install.env; $B/station-bootstrap > $B/install.log 2>&1; echo \$? > $B/install.result"

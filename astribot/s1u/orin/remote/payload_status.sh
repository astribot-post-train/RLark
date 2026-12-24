#!/bin/sh
# payload_status.sh ACCOUNT NAME...: runs on the Orin as root (orin_payloads.py sends it): each payload's status after a
# "payload=NAME" line. One whose service a robot's return removed (its files kept) is installed and started again first.
rl=$(getent passwd "$1" | cut -d: -f6)/rl
shift
for name in "$@"; do
  install=$rl/$name/install
  if "$install" status | grep -qx active=inactive; then
    "$install" && "$install" restart
  fi
  echo "payload=$name"
  "$install" status
done

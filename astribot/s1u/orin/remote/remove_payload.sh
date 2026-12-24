#!/bin/sh
# remove_payload.sh ACCOUNT NAME: runs on the Orin as root (orin_payloads.py sends it): the payload's own removal, where
# it was unpacked.
install=$(getent passwd "$1" | cut -d: -f6)/rl/$2/install
[ ! -x "$install" ] || "$install" remove

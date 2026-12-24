#!/bin/sh
# place_camera_rule.sh ACCOUNT RULE VENDOR...: runs on the Orin as root (orin_host.py sends it): the account's
# ~/rl/.s1u-camera.rules as the udev rule file RULE, in force for the USB devices of each VENDOR at once. Taken out again
# when udev did not take it: the next pass sees no rule and tries again.
rules=$(getent passwd "$1" | cut -d: -f6)/rl/.s1u-camera.rules
rule=$2
shift 2

place() {
  install -m 644 "$rules" "$rule" && udevadm control --reload-rules || return
  for vendor in "$@"; do
    udevadm trigger --subsystem-match=usb --attr-match=idVendor="$vendor" || return
  done
}

place "$@" || { rm -f "$rule"; exit 1; }

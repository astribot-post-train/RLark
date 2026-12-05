#!/bin/sh
# Takes back what s1u-robot placed on the Orin: its payloads' services, the cameras' USB rule, the adb key, the x86's
# login, and the vendor's LED script starts again at the next boot. The payloads' files stay, stopped: a takeover starts
# the same version again without switching it (orin.py, place). The uplink stays: the robot's way to the site.
# Run by RLark on the Orin, as root through the sudo of the robot's account.
set -eu
home=$(getent passwd "${SUDO_USER:?run through sudo}" | cut -d: -f6)
if [ -e "$home/rl/.rlark-payloads" ]; then
  for name in $(cat "$home/rl/.rlark-payloads"); do
    [ ! -x "$home/rl/$name/install" ] || "$home/rl/$name/install" remove
  done
fi
rm -f "$home/.android/adbkey_rlark" /etc/udev/rules.d/70-s1u-camera.rules
udevadm control --reload-rules
[ ! -e "$home/Documents/system_setup.sh" ] || sed -i 's/^#s1u-stopped# //' "$home/Documents/system_setup.sh"
[ ! -e "$home/.ssh/authorized_keys" ] || sed -i '/ s1u-robot$/d' "$home/.ssh/authorized_keys"

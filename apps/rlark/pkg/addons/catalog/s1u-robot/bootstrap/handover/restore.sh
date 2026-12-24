#!/bin/sh
# Starts the vendor's teleoperation again, as it ran before the takeover (idle.sh kept what): run by RLark on the x86,
# as root, after vendor.sh, once the Orin is the vendor's again (release-entry.sh ends the site's adb server, which
# would cut a VR driver that already had the headset). The page's own messages: the VR driver first and the
# teleoperation once that has reported.
# On its own, past this script's end: RLark does not wait for it.
set -eu
if [ -e $kept ]; then
  cat > /run/rlark-teleoperation.sh <<'SCRIPT'
. /run/rlark-vendor.sh
reported() { read_codes 5; has "$vr"; }
if grep -q vr $kept; then
  vendor vr_start_vr_driver true
  n=0
  until reported || [ $n -ge 15 ]; do n=$((n + 1)); sleep 1; done
fi
if grep -q teleoperation $kept; then vendor vr_start_teleop_driver true; fi
rm -f $kept
SCRIPT
  systemctl reset-failed rlark-teleoperation 2>/dev/null || true
  systemd-run --quiet --collect --unit rlark-teleoperation /bin/sh /run/rlark-teleoperation.sh
fi
echo "busy="

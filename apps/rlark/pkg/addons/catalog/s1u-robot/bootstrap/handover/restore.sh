#!/bin/sh
# Starts the vendor's teleoperation again, as it ran before the takeover (idle.sh kept what): run by RLark on the x86, as
# root, once the Orin is the vendor's again (release-entry.sh ends the site's adb server, which would cut a VR driver that
# already had the headset). The page's own messages: the VR driver first and the teleoperation once that has reported.
# On its own, past this script's end: RLark does not wait for it.
set -eu
kept=/var/lib/rlark/handover/teleoperation
if [ -e $kept ]; then
  cat > /run/rlark-teleoperation.sh <<'SCRIPT'
vendor() {
  python3 -c 'import json, sys, urllib.request as web
web.urlopen(web.Request("http://192.168.0.10:5141/msg", data=json.dumps({"msg_id": sys.argv[1], "data": {"start": sys.argv[2] == "true"}}).encode(), headers={"Content-Type": "application/json"}), timeout=5).read()' "$1" "$2"
}
reported() {
  timeout 5 bash -c 'source /opt/ros/noetic/setup.bash; export ROS_MASTER_URI=http://192.168.0.10:11311
exec rostopic echo -n1 /astribot_error_code/multi_error_code' 2>/dev/null | grep -Eq "(^|[\",' ])15[0-9]0[0-9]{4}"
}
kept=/var/lib/rlark/handover/teleoperation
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

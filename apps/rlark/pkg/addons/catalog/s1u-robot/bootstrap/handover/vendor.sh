#!/bin/sh
# What idle.sh and restore.sh know of the vendor's software on the x86: RLark sends this file ahead of them. Kept as a
# file of its own there too, for what restore.sh leaves running past its end.
cat > /run/rlark-vendor.sh <<'VENDOR'
# What of the vendor's teleoperation ran before the takeover: idle.sh writes it, restore.sh starts it again.
kept=/var/lib/rlark/handover/teleoperation
# vendor <message> <true|false>: a button of the vendor's page (its web server, on this machine).
vendor() {
  python3 -c '
import json, sys, urllib.request
message = {"msg_id": sys.argv[1], "data": {"start": sys.argv[2] == "true"}}
request = urllib.request.Request("http://192.168.0.10:5141/msg", data=json.dumps(message).encode(),
                                 headers={"Content-Type": "application/json"})
urllib.request.urlopen(request, timeout=5).read()
' "$1" "$2"
}
# read_codes <seconds>: the status codes the vendor's system monitor publishes of every component, into codes; without
# "data:" in it where the monitor did not answer.
read_codes() {
  codes=$(timeout $(($1 + 2)) bash -c '
    source /opt/ros/noetic/setup.bash
    export ROS_MASTER_URI=http://192.168.0.10:11311
    exec timeout "$0" rostopic echo -n1 /astribot_error_code/multi_error_code' "$1" 2>/dev/null || true)
}
# has <pattern>: whether a status code of that form is among them. Module 12 while the motors are on, 13 while the
# driver runs, 15 while the VR driver does.
has() { echo "$codes" | grep -Eq "(^|[\",' ])$1"; }
motors='12[0-9]{6}' driver='13[0-9]{6}' vr='15[0-9]0[0-9]{4}'
VENDOR
. /run/rlark-vendor.sh

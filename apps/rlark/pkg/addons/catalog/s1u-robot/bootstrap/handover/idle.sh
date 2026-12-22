#!/bin/sh
# Makes the robot free for RLark to take over: run by RLark on the x86, as root. The vendor's teleoperation, which holds
# the robot's SDK and wants every CPU whether or not somebody uses it, is ended by the vendor's own page's message (the
# program by force if it stays); what of it ran is kept in teleoperation for release.sh, which starts the same again.
# Nothing of the robot's power is changed: it prints power=<off|powered|ready>, what the robot is, which RLark then wants
# it to be, so that nothing is lowered or raised. While what the robot is cannot be read it changes nothing and prints
# busy=<why>. The machine's network as the vendor left it is kept for release.sh.
set -eu
began=$(date +%s.%N)
since() { awk -v b="$began" -v n="$(date +%s.%N)" 'BEGIN { printf "%.1f s", n - b }'; }
# A return that still starts what ran before the last takeover stops here.
systemctl stop rlark-teleoperation 2>/dev/null || true
# The vendor's system monitor publishes every component's status codes: module 12 while the motors are on, 13 while the
# driver runs.
read_codes() {
  codes=$(timeout 8 bash -c 'source /opt/ros/noetic/setup.bash; export ROS_MASTER_URI=http://192.168.0.10:11311
exec timeout 6 rostopic echo -n1 /astribot_error_code/multi_error_code' 2>/dev/null || true)
  case $codes in
    *data:*) ;;
    *) echo "busy=读不到机器人的电源状态（厂商的系统监控没有应答），等机器人启动完再试"; exit 0 ;;
  esac
}
read_codes
took="codes $(since)"
# has <pattern>: whether a status code of that form is among them.
has() { echo "$codes" | grep -Eq "(^|[\",' ])$1"; }
kept=/var/lib/rlark/handover/teleoperation
running() { pgrep -f '[v]r_control_main[.]py' >/dev/null; }
# vendor <message> <true|false>: a button of the vendor's page (its web server, on this machine).
vendor() {
  python3 -c 'import json, sys, urllib.request as web
web.urlopen(web.Request("http://192.168.0.10:5141/msg", data=json.dumps({"msg_id": sys.argv[1], "data": {"start": sys.argv[2] == "true"}}).encode(), headers={"Content-Type": "application/json"}), timeout=5).read()' "$1" "$2" 2>/dev/null || true
}
if running; then
  install -d -m 700 /var/lib/rlark/handover
  { echo teleoperation; if has '15[0-9]0[0-9]{4}'; then echo vr; fi; } > $kept
  # As the page's own switch does it: the VR driver (on the Orin), then the teleoperation.
  vendor vr_start_vr_driver false
  vendor vr_start_teleop_driver false
  # The program goes on after the page's messages and after SIGINT; SIGTERM ends it at once.
  n=0
  while running && [ $n -lt 30 ]; do
    case $n in
      5) pkill -TERM -f '[v]r_control_main[.]py' || true ;;
      25) pkill -KILL -f '[v]r_control_main[.]py' || true ;;
    esac
    n=$((n + 1))
    sleep 0.1
  done
  if running; then echo "busy=官方遥操作程序结束不了"; exit 0; fi
  took="$took, teleoperation ended $(since) (n=$n), "
  read_codes
  took="${took}codes $(since)"
fi
# What an ended teleoperation leaves of its CPU shield, by the vendor's own way of ending it.
if [ -d /sys/fs/cgroup/cpuset/user ] && command -v cset >/dev/null; then cset shield --reset >/dev/null 2>&1 || true; fi
if [ -d /sys/fs/cgroup/cpuset/user ]; then echo "busy=厂商遥操作独占的 CPU 分组还在（cset shield）"; exit 0; fi
keep=/var/lib/rlark/handover/system-connections
if [ ! -d $keep ] && [ -d /etc/NetworkManager/system-connections ]; then
  install -d -m 700 $keep
  cp -p /etc/NetworkManager/system-connections/* $keep/ 2>/dev/null || true
fi
if has '13[0-9]{6}'; then echo "power=ready"; elif has '12[0-9]{6}'; then echo "power=powered"; else echo "power=off"; fi
echo "took=$took"
echo "busy="

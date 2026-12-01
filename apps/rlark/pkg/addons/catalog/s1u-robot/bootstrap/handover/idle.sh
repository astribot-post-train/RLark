#!/bin/sh
# Makes the robot free for RLark to take over: run by RLark on the x86, as root. While the vendor's teleoperation runs
# it changes nothing and prints busy=<why>. Else it lowers the robot as it is always lowered: the driver first, which
# lets the arms sink, five seconds, then the motors. What RLark's node profile changes on the machine without a copy of
# its own is kept here (release.sh puts it back).
set -eu
ros() {
  timeout 15 bash -c 'source /opt/ros/noetic/setup.bash; export ROS_MASTER_URI=http://192.168.0.10:11311; exec "$@"' ros "$@"
}
driver() { pgrep -x astribot_driver >/dev/null; }
# The vendor's system monitor publishes a status code of module 12 while the motors are on.
powered() { ros timeout 5 rostopic echo -n1 /astribot_error_code/multi_error_code 2>/dev/null | grep -Eq '(^|[",])12[0-9]{6}'; }
gone() {  # gone <check>: waits up to 30 s until it no longer holds
  n=0
  while "$1"; do
    n=$((n + 1))
    [ $n -lt 30 ] || return 1
    sleep 1
  done
}
if pgrep -f '[v]r_control_main[.]py' >/dev/null; then echo "busy=厂商遥操作在跑，先退出遥操作"; exit 0; fi
if driver; then
  ros rosservice call /astribot_system_monitor/driver_command "data: false" >/dev/null 2>&1 || true
  gone driver || { echo "busy=驱动关不掉，请在现场的厂商页面关驱动、下电"; exit 0; }
  sleep 5
fi
if powered; then
  ros rosservice call /astribot_system_monitor/power_command "data: false" >/dev/null 2>&1 || true
  gone powered || { echo "busy=电机下不了电，请在现场的厂商页面下电"; exit 0; }
fi
# What an ended teleoperation leaves of its CPU shield, by the vendor's own way of ending it.
if [ -d /sys/fs/cgroup/cpuset/user ] && command -v cset >/dev/null; then cset shield --reset >/dev/null 2>&1 || true; fi
if [ -d /sys/fs/cgroup/cpuset/user ]; then echo "busy=厂商遥操作独占的 CPU 分组还在（cset shield）"; exit 0; fi
keep=/var/lib/rlark/handover/system-connections
if [ ! -d $keep ] && [ -d /etc/NetworkManager/system-connections ]; then
  install -d -m 700 $keep
  cp -p /etc/NetworkManager/system-connections/* $keep/ 2>/dev/null || true
fi
echo "busy="

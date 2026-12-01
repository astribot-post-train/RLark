#!/bin/sh
# Whether the vendor's software lets go of the robot, for RLark to take it over: run by RLark on the x86, as root. Nothing
# of the robot's power is changed: it prints power=<off|powered|ready>, what the robot is, which RLark then wants it to
# be, so that nothing is lowered or raised. While the vendor's teleoperation runs, or what the robot is cannot be read,
# it changes nothing and prints busy=<why>. The machine's network as the vendor left it is kept for release.sh.
set -eu
# The program holds the robot's SDK while it is open, whether or not somebody wears the headset.
if pid=$(pgrep -o -f '[v]r_control_main[.]py'); then
  echo "busy=官方遥操作程序还开着（进程 $pid，从 $(date -d "$(ps -o lstart= -p "$pid" 2>/dev/null)" '+%m-%d %H:%M' 2>/dev/null) 起），没人操作也算：先在厂商页面停止遥操作"
  exit 0
fi
# The vendor's system monitor publishes every component's status codes: module 12 while the motors are on, 13 while the
# driver runs.
codes=$(timeout 8 bash -c 'source /opt/ros/noetic/setup.bash; export ROS_MASTER_URI=http://192.168.0.10:11311
exec timeout 6 rostopic echo -n1 /astribot_error_code/multi_error_code' 2>/dev/null || true)
case $codes in
  *data:*) ;;
  *) echo "busy=读不到机器人的电源状态（厂商的系统监控没有应答），等机器人启动完再试"; exit 0 ;;
esac
has() { echo "$codes" | grep -Eq "(^|[\",' ])$1[0-9]{6}"; }
# What an ended teleoperation leaves of its CPU shield, by the vendor's own way of ending it.
if [ -d /sys/fs/cgroup/cpuset/user ] && command -v cset >/dev/null; then cset shield --reset >/dev/null 2>&1 || true; fi
if [ -d /sys/fs/cgroup/cpuset/user ]; then echo "busy=厂商遥操作独占的 CPU 分组还在（cset shield）"; exit 0; fi
keep=/var/lib/rlark/handover/system-connections
if [ ! -d $keep ] && [ -d /etc/NetworkManager/system-connections ]; then
  install -d -m 700 $keep
  cp -p /etc/NetworkManager/system-connections/* $keep/ 2>/dev/null || true
fi
if has 13; then echo "power=ready"; elif has 12; then echo "power=powered"; else echo "power=off"; fi
echo "busy="

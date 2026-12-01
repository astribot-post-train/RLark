#!/bin/sh
# Whether the vendor's software lets go of the robot: run by RLark on the x86, as root, before it takes the robot over.
# Prints busy=<why> while it does not. What RLark's node profile changes on the machine without a copy of its own is
# kept here first (release.sh puts it back).
set -eu
if pgrep -f '[v]r_control_main[.]py' >/dev/null; then echo "busy=厂商遥操作在跑，先在厂商页面退出遥操作"; exit 0; fi
if pgrep -x astribot_driver >/dev/null; then echo "busy=厂商驱动在跑，先在厂商页面关驱动、下电"; exit 0; fi
# What an ended teleoperation leaves of its CPU shield, by the vendor's own way of ending it.
if [ -d /sys/fs/cgroup/cpuset/user ] && command -v cset >/dev/null; then cset shield --reset >/dev/null 2>&1 || true; fi
if [ -d /sys/fs/cgroup/cpuset/user ]; then echo "busy=厂商遥操作独占的 CPU 分组还在（cset shield）"; exit 0; fi
keep=/var/lib/rlark/handover/system-connections
if [ ! -d $keep ] && [ -d /etc/NetworkManager/system-connections ]; then
  install -d -m 700 $keep
  cp -p /etc/NetworkManager/system-connections/* $keep/ 2>/dev/null || true
fi
echo "busy="

#!/bin/sh
# Restarts the whole robot, the Orin and this x86, as the vendor control centre's 重启 does. Prints busy=<why> and
# restarts nothing while the driver runs. Run by RLark on the x86, as root.
set -eu
if pgrep -x astribot_driver >/dev/null; then echo "busy=厂商驱动在跑"; exit 0; fi
echo "busy="
bash -c 'source /opt/ros/noetic/setup.bash; export ROS_MASTER_URI=http://192.168.0.10:11311
timeout 10 rosservice call /astribot_system_monitor/reboot_command "data: true"' >/dev/null 2>&1 || systemctl reboot

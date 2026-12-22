#!/bin/sh
# accessory_monitor.sh ORIN_ADDRESS ROBOT_ADDRESS: runs on the Orin as its account (orin_host.py sends it) and starts the
# vendor's accessory monitor again as the vendor starts it.
export ROS_MASTER_URI="http://$2:11311" ROS_IP="$1" ROS_HOSTNAME="$1"
export ASTRIBOT_ROS=1 ASTRIBOT_ROS_INSTALL_PATH=/opt/ros/noetic ASTRIBOT_CAMERA_INFO_PATH=/etc/config/camera_info.json
export ASTRIBOT_CAMERA_INSTALL_PATH="$HOME/astribot_workspace/astribot_device_driver/astribot_camera_abs"
pkill -f '^python3 .*acc_system_monitor.py'
cd ~/astribot_workspace/astribot_scripts || exit 0
setsid bash -c 'source /opt/ros/noetic/setup.sh; exec python3 acc_system_monitor.py' \
  > /tmp/s1u-accessory-monitor.log 2>&1 < /dev/null &

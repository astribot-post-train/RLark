#!/bin/sh
# start_vendor.sh accessory_monitor|cameras ORIN_ADDRESS ROBOT_ADDRESS: runs on the Orin as its account and starts that
# program of the vendor's with the environment its boot scripts give it: the accessory monitor again (one that runs is
# ended), or the camera driver, which must be stopped.
export ROS_MASTER_URI="http://$3:11311" ROS_IP="$2"
export ASTRIBOT_ROS=1 ASTRIBOT_ROS_INSTALL_PATH=/opt/ros/noetic ASTRIBOT_CAMERA_INFO_PATH=/etc/config/camera_info.json
export ASTRIBOT_CAMERA_INSTALL_PATH="$HOME/astribot_workspace/astribot_device_driver/astribot_camera_abs"
scripts=$HOME/astribot_workspace/astribot_scripts
case $1 in
  accessory_monitor)
    export ROS_HOSTNAME="$2"
    pkill -f '^python3 .*acc_system_monitor.py'
    cd "$scripts" || exit 0
    setsid bash -c 'source /opt/ros/noetic/setup.sh; exec python3 acc_system_monitor.py' \
      > /tmp/s1u-accessory-monitor.log 2>&1 < /dev/null &
    ;;
  cameras)
    setsid bash "$scripts/scripts/debug_scripts/debug_low_camera.sh" > /tmp/s1u-camera-start.log 2>&1 < /dev/null &
    ;;
esac

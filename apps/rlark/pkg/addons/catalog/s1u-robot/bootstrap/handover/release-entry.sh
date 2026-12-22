#!/bin/sh
# Takes back what s1u-robot placed on the Orin: its payloads' services, the vendor's camera files (their driver is
# started again), the NTP names, the cameras' USB rule, the adb key, the x86's login, and the vendor's LED script starts
# again at the next boot. The payloads' files stay, stopped: a takeover starts the same version again without switching
# it (orin.py, place). The uplink stays: the robot's way to the site. So do people's keys, as on the x86.
# Run by RLark on the Orin, as root through the sudo of the robot's account.
set -eu
home=$(getent passwd "${SUDO_USER:?run through sudo}" | cut -d: -f6)
if [ -e "$home/rl/.rlark-payloads" ]; then
  for name in $(cat "$home/rl/.rlark-payloads"); do
    [ ! -x "$home/rl/$name/install" ] || "$home/rl/$name/install" remove
  done
fi
# The vendor's files as camera_timestamps.py kept them, and its driver started on them. One the vendor has replaced
# since (it is not as written.json says we left it) is newer than the kept one and stays.
kept=$home/rl/camera-timestamps workspace=$home/astribot_workspace
driver=$workspace/astribot_device_driver/astribot_camera_abs
scripts=$workspace/astribot_scripts/scripts/debug_scripts
config=$driver/astribot_camera/config/camera_config
back() {
  [ -e "$kept/$1" ] && [ -e "$2" ] || return 0
  [ ! -e "$kept/written.json" ] || grep -q "\"$1\": \"$(md5sum <"$2" | cut -d' ' -f1)\"" "$kept/written.json" || return 0
  cp "$kept/$1" "$2.rlark"
  chown "$SUDO_USER:" "$2.rlark"
  chmod --reference="$2" "$2.rlark"
  mv "$2.rlark" "$2"
}
if [ -e "$kept/libastribot_camera_lib.vendor.so" ]; then
  sudo -Hu "$SUDO_USER" bash "$scripts/debug_stop_camera.sh" </dev/null >/dev/null 2>&1 || true
  back libastribot_camera_lib.vendor.so "$driver/astribot_camera/lib/libastribot_camera_lib.so"
  back camera_config.vendor.yaml "$config/camera_config.yaml"
  for side in left right; do
    back "per_camera_config.${side}_hand_camera_color.yaml" "$config/per_camera_config/${side}_hand_camera_color.yaml"
  done
  back vendor_camera_config.realsense_D405.yaml "$config/vendor_camera_config/realsense_D405.yaml"
  for mode in low high; do
    back "camera_params.astribot_camera_parameter_$mode.json" "$workspace/astribot_scripts/camera_params/astribot_camera_parameter_$mode.json"
    back "debug_${mode}_camera.sh" "$scripts/debug_${mode}_camera.sh"
  done
  rm -f "$config/per_camera_config/rlark_head_color_depth.yaml" "$kept/uvckeep.so"
  setsid sudo -Hu "$SUDO_USER" env ASTRIBOT_ROS=1 ASTRIBOT_ROS_INSTALL_PATH=/opt/ros/noetic ROS_IP=192.168.0.11 \
    ROS_MASTER_URI=http://192.168.0.10:11311 ASTRIBOT_CAMERA_INFO_PATH=/etc/config/camera_info.json \
    ASTRIBOT_CAMERA_INSTALL_PATH="$driver" sh -c 'exec bash "$0" >/tmp/s1u-camera-start.log 2>&1' "$scripts/debug_low_camera.sh" \
    </dev/null >/dev/null 2>&1 &
fi
sed -i '/ # s1u-robot$/d' /etc/hosts
rm -f "$home/.android/adbkey_rlark" /etc/udev/rules.d/70-s1u-camera.rules
udevadm control --reload-rules
[ ! -e "$home/Documents/system_setup.sh" ] || sed -i 's/^#s1u-stopped# //' "$home/Documents/system_setup.sh"
[ ! -e "$home/.ssh/authorized_keys" ] || sed -i '/ s1u-robot$/d' "$home/.ssh/authorized_keys"

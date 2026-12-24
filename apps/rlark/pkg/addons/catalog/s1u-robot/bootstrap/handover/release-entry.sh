#!/bin/sh
# Takes back what s1u-robot placed on the Orin: its payloads' services, the vendor's camera files (their driver is
# started again), the NTP names, the cameras' USB rule, the adb key, the x86's login, and the vendor's LED script starts
# again at the next boot. The payloads' files stay, stopped: a takeover starts the same version again without switching
# it (orin.py, place). The uplink stays: the robot's way to the site. So do people's keys, as on the x86.
# Run by RLark on the Orin, as root through the sudo of the robot's account.
set -eu
home=$(getent passwd "${SUDO_USER:?run through sudo}" | cut -d: -f6)
kept=$home/rl/camera-timestamps workspace=$home/astribot_workspace
driver=$workspace/astribot_device_driver/astribot_camera_abs
scripts=$workspace/astribot_scripts/scripts/debug_scripts parameters=$workspace/astribot_scripts/camera_params
config=$driver/astribot_camera/config/camera_config

remove_payloads() {
  for name in $(cat "$home/rl/.rlark-payloads"); do
    [ ! -x "$home/rl/$name/install" ] || "$home/rl/$name/install" remove
  done
}
# as_left KEPT FILE: FILE is as camera_timestamps.py left it (written.json has its md5), not one the vendor has replaced
# since, which is newer than the kept one. Its first run writes written.json last: cut short, it left none.
as_left() {
  [ -e "$kept/written.json" ] || return 0
  sum=$(md5sum <"$2" | cut -d' ' -f1)
  grep -q "\"$1\": \"$sum\"" "$kept/written.json"
}
# back KEPT FILE: the vendor's file as camera_timestamps.py kept it, in FILE's place with FILE's mode.
back() {
  [ -e "$kept/$1" ] && [ -e "$2" ] || return 0
  as_left "$1" "$2" || return 0
  cp "$kept/$1" "$2.rlark"
  chown "$SUDO_USER:" "$2.rlark"
  chmod --reference="$2" "$2.rlark"
  mv "$2.rlark" "$2"
}
# Each file camera_timestamps.py changes (its FILES), by the name of the vendor's original in $kept.
restore_camera_files() {
  while read -r name file; do back "$name" "$file"; done <<FILES
libastribot_camera_lib.vendor.so $driver/astribot_camera/lib/libastribot_camera_lib.so
camera_config.vendor.yaml $config/camera_config.yaml
per_camera_config.left_hand_camera_color.yaml $config/per_camera_config/left_hand_camera_color.yaml
per_camera_config.right_hand_camera_color.yaml $config/per_camera_config/right_hand_camera_color.yaml
vendor_camera_config.realsense_D405.yaml $config/vendor_camera_config/realsense_D405.yaml
camera_params.astribot_camera_parameter_low.json $parameters/astribot_camera_parameter_low.json
debug_low_camera.sh $scripts/debug_low_camera.sh
camera_params.astribot_camera_parameter_high.json $parameters/astribot_camera_parameter_high.json
debug_high_camera.sh $scripts/debug_high_camera.sh
FILES
  rm -f "$config/per_camera_config/rlark_head_color_depth.yaml" "$kept/uvckeep.so"
}
stop_camera_driver() {
  sudo -Hu "$SUDO_USER" bash "$scripts/debug_stop_camera.sh" </dev/null >/dev/null 2>&1 || true
}
# Started the vendor's way, on its own past this script's end; the account opens the log itself, which is its file.
start_camera_driver() {
  start="exec bash '$scripts/debug_low_camera.sh' >/tmp/s1u-camera-start.log 2>&1"
  setsid sudo -Hu "$SUDO_USER" env ASTRIBOT_ROS=1 ASTRIBOT_ROS_INSTALL_PATH=/opt/ros/noetic ROS_IP=192.168.0.11 \
    ROS_MASTER_URI=http://192.168.0.10:11311 ASTRIBOT_CAMERA_INFO_PATH=/etc/config/camera_info.json \
    ASTRIBOT_CAMERA_INSTALL_PATH="$driver" sh -c "$start" </dev/null >/dev/null 2>&1 &
}

if [ -e "$home/rl/.rlark-payloads" ]; then remove_payloads; fi
if [ -e "$kept/libastribot_camera_lib.vendor.so" ]; then
  stop_camera_driver
  restore_camera_files
  start_camera_driver
fi
sed -i '/ # s1u-robot$/d' /etc/hosts
rm -f "$home/.android/adbkey_rlark" /etc/udev/rules.d/70-s1u-camera.rules
udevadm control --reload-rules
[ ! -e "$home/Documents/system_setup.sh" ] || sed -i 's/^#s1u-stopped# //' "$home/Documents/system_setup.sh"
[ ! -e "$home/.ssh/authorized_keys" ] || sed -i '/ s1u-robot$/d' "$home/.ssh/authorized_keys"

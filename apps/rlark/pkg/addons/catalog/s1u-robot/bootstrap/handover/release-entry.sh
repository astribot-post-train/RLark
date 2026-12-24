#!/bin/sh
# Generated from astribot/s1u/orin/release_entry.sh and the programs it runs (orin.py --release-entry).
set -eu
: "${SUDO_USER:?run through sudo}"

restore_camera_files() {
  sudo -Hu "$SUDO_USER" python3 - "$@" <<'END_OF_PROGRAM'
"""Runs on an S1U Orin as its account when the Addon leaves the robot (orin.py) or RLark gives it back
(release_entry.sh): the vendor's camera files as camera_timestamps.py kept them. The camera driver is left stopped:
start_vendor.sh starts it the vendor's way.

    python3 - CHANGED    the JSON of camera_timestamps.changed_files()
"""
import hashlib
import json
import os
import shutil
import subprocess
import sys
from pathlib import Path

changed = json.loads(sys.argv[1])
home = Path.home()
kept = home / changed["kept"]
subprocess.run(["bash", str(home / changed["stop"])], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
record = kept / "written.json"
written = json.loads(record.read_text()) if record.exists() else {}
for name, original in changed["files"].items():
    path = home / name
    if not path.exists() or not (kept / original).exists():
        continue  # one the vendor's software has no more is not made again
    md5 = hashlib.md5(path.read_bytes()).hexdigest()
    if written.get(original, md5) == md5:  # else the vendor has replaced it since: newer than the kept one, it stays
        staged = path.with_name(path.name + ".rlark")
        shutil.copyfile(kept / original, staged)
        shutil.copymode(path, staged)
        os.replace(staged, path)
for name in changed["added"]:
    (home / name).unlink(missing_ok=True)
END_OF_PROGRAM
}

start_vendor() {
  sudo -Hu "$SUDO_USER" sh -es "$@" <<'END_OF_PROGRAM'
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
END_OF_PROGRAM
}

take_back_system() {
  sh -es "$@" <<'END_OF_PROGRAM'
#!/bin/sh
# take_back_system.sh RULE: runs on the Orin as root when RLark gives the robot back: the cameras' udev rule file RULE
# and RLark's lines of /etc/hosts.
rm -f "$1" && udevadm control --reload-rules && sed -i '/ # s1u-robot$/d' /etc/hosts
END_OF_PROGRAM
}

take_back() {
  sudo -Hu "$SUDO_USER" sh -es "$@" <<'END_OF_PROGRAM'
#!/bin/sh
# take_back.sh LAUNCHER [OPERATOR]: runs on the Orin as its account when RLark gives the robot back: the adb key, the
# line commented out of LAUNCHER (end_stopped.sh) and the x86's own login, after which nothing reaches the Orin as the
# account. With OPERATOR the Addon leaves for good: the list of payloads and people's keys, whose comments start with
# it.
rm -f ~/.android/adbkey_rlark
[ -z "${2:-}" ] || rm -f ~/rl/.rlark-payloads
[ ! -e ~/"$1" ] || sed -i 's/^#s1u-stopped# //' ~/"$1"
[ ! -e ~/.ssh/authorized_keys ] || sed -i -e '/ s1u-robot$/d' ${2:+-e "/$2/d"} ~/.ssh/authorized_keys
END_OF_PROGRAM
}

changed_camera_files='{
 "stop": "astribot_workspace/astribot_scripts/scripts/debug_scripts/debug_stop_camera.sh",
 "kept": "rl/camera-timestamps",
 "files": {
  "astribot_workspace/astribot_device_driver/astribot_camera_abs/astribot_camera/lib/libastribot_camera_lib.so": "libastribot_camera_lib.vendor.so",
  "astribot_workspace/astribot_device_driver/astribot_camera_abs/astribot_camera/config/camera_config/camera_config.yaml": "camera_config.vendor.yaml",
  "astribot_workspace/astribot_device_driver/astribot_camera_abs/astribot_camera/config/camera_config/per_camera_config/left_hand_camera_color.yaml": "per_camera_config.left_hand_camera_color.yaml",
  "astribot_workspace/astribot_device_driver/astribot_camera_abs/astribot_camera/config/camera_config/per_camera_config/right_hand_camera_color.yaml": "per_camera_config.right_hand_camera_color.yaml",
  "astribot_workspace/astribot_device_driver/astribot_camera_abs/astribot_camera/config/camera_config/vendor_camera_config/realsense_D405.yaml": "vendor_camera_config.realsense_D405.yaml",
  "astribot_workspace/astribot_scripts/camera_params/astribot_camera_parameter_low.json": "camera_params.astribot_camera_parameter_low.json",
  "astribot_workspace/astribot_scripts/camera_params/astribot_camera_parameter_high.json": "camera_params.astribot_camera_parameter_high.json",
  "astribot_workspace/astribot_scripts/scripts/debug_scripts/debug_low_camera.sh": "debug_low_camera.sh",
  "astribot_workspace/astribot_scripts/scripts/debug_scripts/debug_high_camera.sh": "debug_high_camera.sh"
 },
 "added": [
  "astribot_workspace/astribot_device_driver/astribot_camera_abs/astribot_camera/config/camera_config/per_camera_config/rlark_head_color_depth.yaml",
  "rl/camera-timestamps/uvckeep.so"
 ]
}'

# Takes back what s1u-robot placed on the Orin: its payloads' services, the vendor's camera files (their driver is
# started again), the NTP names, the cameras' USB rule, the adb key, the x86's login, and the vendor's LED script starts
# again at the next boot. The payloads' files stay, stopped: a takeover starts the same version again without switching
# it (orin_payloads.py). The uplink stays: the robot's way to the site. So do people's keys, as on the x86.
# Run by RLark on the Orin, as root through the sudo of the robot's account.
home=$(getent passwd "$SUDO_USER" | cut -d: -f6)
if [ -e "$home/rl/.rlark-payloads" ]; then
  for name in $(cat "$home/rl/.rlark-payloads"); do
    [ ! -x "$home/rl/$name/install" ] || "$home/rl/$name/install" remove
  done
fi
if [ -e "$home/rl/camera-timestamps/libastribot_camera_lib.vendor.so" ]; then
  restore_camera_files "$changed_camera_files"
  start_vendor cameras 192.168.0.11 192.168.0.10
fi
take_back_system /etc/udev/rules.d/70-s1u-camera.rules
take_back Documents/system_setup.sh

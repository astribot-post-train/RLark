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

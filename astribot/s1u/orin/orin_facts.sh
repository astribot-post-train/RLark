#!/bin/sh
# One-pass read-only probe of the Orin (orin.py Orin.root): prints key=value lines.
# Arguments: $1=uplink_unit $2=camera_rule $3=robot_address $4..=retired_units
uplink="$1"
camera_rule="$2"
robot_address="$3"
shift 3
retired_units="$*"

emit() {
  printf '%s=%s\n' "$1" "$(printf '%s' "$2" | tr '\n' ' ')"
}

emit unit "$(sha256sum "/etc/systemd/system/$uplink" 2>/dev/null | cut -c1-64)"
emit active "$(systemctl is-active "$uplink" 2>/dev/null)"
emit forwarding "$(cat /proc/sys/net/ipv4/ip_forward 2>/dev/null)"
emit addresses "$(for device in $(ip -4 route show default | grep -o 'dev [^ ]*' | cut -d' ' -f2 | sort -u); do ip -4 -o addr show dev "$device" | awk '{print $4}' | cut -d/ -f1; done)"
emit retired "$(for unit in $retired_units; do [ ! -e "/etc/systemd/system/$unit.service" ] || echo "$unit"; done)"
emit camera "$(cat "$camera_rule" 2>/dev/null)"
emit ntp_hosts "$(grep ' # s1u-robot$' /etc/hosts 2>/dev/null | tr '\n' '|')"
emit host_keys "$(cut -d' ' -f1,2 /etc/ssh/ssh_host_*_key.pub 2>/dev/null | sort | tr '\n' ',')"
emit time_chain "$(for name in ptp4l phc2sys; do pgrep -x "$name" > /dev/null || echo "$name"; done)"
emit time_chain_log "$(tail -n 4 "$(ls -t ~/logs/systemd_log/watch_log_ptp_sync_time_orin_*.log 2>/dev/null | head -1)" 2>/dev/null | cut -c1-160 | tr '\n' '|')"
emit time_chain_ntp "$(
  printf 'hosts=%s' "$(grep -c ' # s1u-robot$' /etc/hosts 2>/dev/null)"
  for tool in ntpdate chronyd; do command -v "$tool" > /dev/null && printf ' %s' "$tool"; done
  for name in $(grep ' # s1u-robot$' /etc/hosts 2>/dev/null | cut -d' ' -f2); do
    printf ' %s=' "$name"
    python3 -c "import socket, sys; c = socket.socket(2, 2); c.settimeout(3); c.sendto(b'#' + bytes(47), (sys.argv[1], 123)); print(len(c.recv(64)), end='')" "$name" 2>/dev/null || printf none
  done
  printf ' |'
  ls /usr/sbin/chronyd /usr/sbin/ntpdate /usr/bin/ntpdate 2>/dev/null | tr '\n' ' '
  printf '|'
  sed -n '135,215p' ~/start_script/orin_sync.sh 2>/dev/null | grep -v '^ *#' | grep -v '^ *$' | cut -c1-110 | tr '\n' '|'
)"
emit time_chain_running "$(pgrep -a ptp4l | cut -d' ' -f2- | head -1; pgrep -a phc2sys | cut -d' ' -f2- | head -1)"
emit camera_driver "$(awk '/PROJECT_NAME: "astribot_camera_abs"/ {f = 1} f && /PROJECT_GIT_HASH/ {gsub(/"/, "", $2); print $2; exit}' ~/astribot_workspace/VERSION.yaml 2>/dev/null)"
emit head_firmware "$(grep -aoE 'Firmware version: [0-9.]+' ~/Log/OrbbecSDK.log.txt 2>/dev/null | tail -1 | cut -d' ' -f3)"
emit vendor_ros "$(
  timeout 3 bash -c "echo > /dev/tcp/$robot_address/11311" 2>/dev/null && printf 'master reached' || printf 'master not reached'
  printf '; %s ROS processes' "$(pgrep -c -f 'roslaunch|rosmaster|_node|rosrun')"
  printf '; ROS_MASTER_URI in the vendor env: '
  grep -h ROS_MASTER_URI ~/astribot_workspace/*.sh ~/.bashrc 2>/dev/null | head -2 | tr '\n' ' '
)"
# nvpmodel -q also prints errors after the mode on some releases; its status file holds the mode alone.
emit power_mode "$(sed -n 's/^pmode://p' /var/lib/nvpmodel/status 2>/dev/null)"
# The camera library's md5, the head's (camera id 9) configuration file and the left wrist's color size, WxH
# (camera_timestamps.py).
emit camera_library "$(d=~/astribot_workspace/astribot_device_driver/astribot_camera_abs/astribot_camera; md5sum < $d/lib/libastribot_camera_lib.so 2>/dev/null | cut -c1-32; sed -n '/^ *- id: 9$/,/config_file/ s/^ *config_file: *"\(.*\)"/\1/p' $d/config/camera_config/camera_config.yaml 2>/dev/null; sed -n 's/^ *color: *\[\([0-9]*\), *\([0-9]*\)\].*/\1x\2/p' $d/config/camera_config/per_camera_config/left_hand_camera_color.yaml 2>/dev/null)"
# The vendor's accessory monitor (it serves the camera driver's start and stop): registered with the x86's master or
# not, its process's age and the Orin's uptime in seconds (-1: no process).
emit accessory_monitor "$(
  python3 -c "import socket, sys, xmlrpc.client; socket.setdefaulttimeout(3); print('registered' if xmlrpc.client.ServerProxy(sys.argv[1]).lookupService('/rlark', sys.argv[2])[0] == 1 else 'unregistered', end='')" "http://$robot_address:11311" /astribot_system_monitor/camera_control_command 2>/dev/null || printf 'unreached'
  printf ' %s %s' "$(ps -o etimes= -p "$(pgrep -f '^python3 .*acc_system_monitor.py' | head -1)" 2>/dev/null | tr -d ' ' | grep . || echo -1)" "$(cut -d. -f1 /proc/uptime)"
)"

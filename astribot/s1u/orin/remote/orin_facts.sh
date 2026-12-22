#!/bin/sh
# One-pass read-only probe of the Orin, run as its account (orin_host.py sends it): prints key=value lines.
# Arguments: $1=uplink_unit $2=camera_rule $3=robot_address
uplink="$1"
camera_rule="$2"
robot_address="$3"

emit() {
  printf '%s=%s\n' "$1" "$(printf '%s' "$2" | tr '\n' ' ')"
}

uplink_addresses() {  # of every device a default route leaves by
  for device in $(ip -4 route show default | grep -o 'dev [^ ]*' | cut -d' ' -f2 | sort -u); do
    ip -4 -o addr show dev "$device" | awk '{print $4}' | cut -d/ -f1
  done
}

time_chain_missing() {
  for name in ptp4l phc2sys; do pgrep -x "$name" > /dev/null || echo "$name"; done
}

time_chain_log() {
  log=$(ls -t ~/logs/systemd_log/watch_log_ptp_sync_time_orin_*.log 2>/dev/null | head -1)
  tail -n 4 "$log" 2>/dev/null | cut -c1-160 | tr '\n' '|'
}

answers_ntp() {  # the length of NAME's answer to one NTP request, or none
  python3 -c "import socket, sys; c = socket.socket(2, 2); c.settimeout(3); c.sendto(b'#' + bytes(47), (sys.argv[1], 123)); print(len(c.recv(64)), end='')" \
    "$1" 2>/dev/null || printf none
}

# The step of the vendor's start script that waits for an NTP answer before it starts the time chain: the names it asks,
# the tools it has, its lines.
time_chain_ntp() {
  printf 'hosts=%s' "$(grep -c ' # s1u-robot$' /etc/hosts 2>/dev/null)"
  for tool in ntpdate chronyd; do command -v "$tool" > /dev/null && printf ' %s' "$tool"; done
  for name in $(grep ' # s1u-robot$' /etc/hosts 2>/dev/null | cut -d' ' -f2); do
    printf ' %s=%s' "$name" "$(answers_ntp "$name")"
  done
  printf ' |'
  ls /usr/sbin/chronyd /usr/sbin/ntpdate /usr/bin/ntpdate 2>/dev/null | tr '\n' ' '
  printf '|'
  sed -n '135,215p' ~/start_script/orin_sync.sh 2>/dev/null | grep -v '^ *#' | grep -v '^ *$' | cut -c1-110 | tr '\n' '|'
}

vendor_ros() {
  timeout 3 bash -c "echo > /dev/tcp/$robot_address/11311" 2>/dev/null && printf 'master reached' || printf 'master not reached'
  printf '; %s ROS processes' "$(pgrep -c -f 'roslaunch|rosmaster|_node|rosrun')"
  printf '; ROS_MASTER_URI in the vendor env: '
  grep -h ROS_MASTER_URI ~/astribot_workspace/*.sh ~/.bashrc 2>/dev/null | head -2 | tr '\n' ' '
}

# The camera library's md5, the head's (camera id 9) configuration file, the left wrist's color size, WxH, and the md5
# of the stream keeper the driver's start script loads (camera_timestamps.py).
camera_library() {
  camera=~/astribot_workspace/astribot_device_driver/astribot_camera_abs/astribot_camera
  config=$camera/config/camera_config
  md5sum < "$camera/lib/libastribot_camera_lib.so" 2>/dev/null | cut -c1-32
  sed -n '/^ *- id: 9$/,/config_file/ s/^ *config_file: *"\(.*\)"/\1/p' "$config/camera_config.yaml" 2>/dev/null
  sed -n 's/^ *color: *\[\([0-9]*\), *\([0-9]*\)\].*/\1x\2/p' "$config/per_camera_config/left_hand_camera_color.yaml" 2>/dev/null
  uvckeep=$(sed -n 's/^export LD_PRELOAD=//p' ~/astribot_workspace/astribot_scripts/scripts/debug_scripts/debug_low_camera.sh 2>/dev/null)
  [ ! -e "$uvckeep" ] || md5sum < "$uvckeep" | cut -c1-32
}

# The vendor's accessory monitor (it serves the camera driver's start and stop): registered with the x86's master or
# not, its process's age and the Orin's uptime in seconds (-1: no process).
accessory_monitor() {
  python3 -c "import socket, sys, xmlrpc.client; socket.setdefaulttimeout(3); print('registered' if xmlrpc.client.ServerProxy(sys.argv[1]).lookupService('/rlark', sys.argv[2])[0] == 1 else 'unregistered', end='')" \
    "http://$robot_address:11311" /astribot_system_monitor/camera_control_command 2>/dev/null || printf unreached
  pid=$(pgrep -f '^python3 .*acc_system_monitor.py' | head -1)
  age=$(ps -o etimes= -p "$pid" 2>/dev/null | tr -d ' ')
  printf ' %s %s' "${age:--1}" "$(cut -d. -f1 /proc/uptime)"
}

emit unit "$(sha256sum "/etc/systemd/system/$uplink" 2>/dev/null | cut -c1-64)"
emit active "$(systemctl is-active "$uplink" 2>/dev/null)"
emit forwarding "$(cat /proc/sys/net/ipv4/ip_forward 2>/dev/null)"
emit addresses "$(uplink_addresses)"
emit camera "$(cat "$camera_rule" 2>/dev/null)"
emit ntp_hosts "$(grep ' # s1u-robot$' /etc/hosts 2>/dev/null | tr '\n' '|')"
emit host_keys "$(cut -d' ' -f1,2 /etc/ssh/ssh_host_*_key.pub 2>/dev/null | sort | tr '\n' ',')"
emit time_chain "$(time_chain_missing)"
emit time_chain_log "$(time_chain_log)"
emit time_chain_ntp "$(time_chain_ntp)"
emit time_chain_running "$(pgrep -a ptp4l | cut -d' ' -f2- | head -1; pgrep -a phc2sys | cut -d' ' -f2- | head -1)"
emit camera_driver "$(awk '/PROJECT_NAME: "astribot_camera_abs"/ {f = 1} f && /PROJECT_GIT_HASH/ {gsub(/"/, "", $2); print $2; exit}' ~/astribot_workspace/VERSION.yaml 2>/dev/null)"
emit head_firmware "$(grep -aoE 'Firmware version: [0-9.]+' ~/Log/OrbbecSDK.log.txt 2>/dev/null | tail -1 | cut -d' ' -f3)"
emit vendor_ros "$(vendor_ros)"
# nvpmodel -q also prints errors after the mode on some releases; its status file holds the mode alone.
emit power_mode "$(sed -n 's/^pmode://p' /var/lib/nvpmodel/status 2>/dev/null)"
emit camera_library "$(camera_library)"
emit accessory_monitor "$(accessory_monitor)"

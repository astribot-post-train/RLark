#!/bin/sh
# Makes the robot free for RLark to take over: run by RLark on the x86, as root, after vendor.sh. The vendor's
# teleoperation, which holds the robot's SDK and wants every CPU whether or not somebody uses it, is ended by the
# vendor's own page's message (the program by force if it stays); what of it ran is kept for restore.sh, which starts
# the same again. Nothing of the robot's power is changed: it prints power=<off|powered|ready>, what the robot is, which
# RLark then wants it to be, so that nothing is lowered or raised. While what the robot is cannot be read it changes
# nothing and prints busy=<why>. The machine's network as the vendor left it is kept for release.sh.
set -eu
busy() { echo "busy=$1"; exit 0; }
began=$(date +%s.%N)
since() { awk -v b="$began" -v n="$(date +%s.%N)" 'BEGIN { printf "%.1f s", n - b }'; }

# must_read_codes: read_codes, or the takeover ends here.
must_read_codes() {
  read_codes 6
  case $codes in
    *data:*) ;;
    *) busy "读不到机器人的电源状态（厂商的系统监控没有应答），等机器人启动完再试" ;;
  esac
}
# wait_until TENTHS COMMAND: whether COMMAND comes to hold before n, the tenths of a second waited, is TENTHS.
wait_until() {
  until "$2"; do
    [ $n -lt "$1" ] || return 1
    n=$((n + 1))
    sleep 0.1
  done
}
teleoperation_ended() { ! pgrep -f '[v]r_control_main[.]py' >/dev/null; }
end_teleoperation() {
  install -d -m 700 /var/lib/rlark/handover
  { echo teleoperation; if has "$vr"; then echo vr; fi; } > $kept
  # As the page's own switch does it: the VR driver (on the Orin), then the teleoperation.
  vendor vr_start_vr_driver false 2>/dev/null || true
  vendor vr_start_teleop_driver false 2>/dev/null || true
  # The program goes on after the page's messages and after SIGINT; SIGTERM ends it at once.
  n=0
  wait_until 5 teleoperation_ended || pkill -TERM -f '[v]r_control_main[.]py' || true
  wait_until 25 teleoperation_ended || pkill -KILL -f '[v]r_control_main[.]py' || true
  wait_until 30 teleoperation_ended || busy "官方遥操作程序结束不了"
}
# What an ended teleoperation leaves of its CPU shield, by the vendor's own way of ending it.
remove_cpu_shield() {
  shield=/sys/fs/cgroup/cpuset/user
  if [ -d $shield ] && command -v cset >/dev/null; then cset shield --reset >/dev/null 2>&1 || true; fi
  if [ -d $shield ]; then busy "厂商遥操作独占的 CPU 分组还在（cset shield）"; fi
}
# Kept whole or not at all: a kept part would pass for the vendor's network at every later takeover.
keep_network() {
  from=/etc/NetworkManager/system-connections keep=/var/lib/rlark/handover/system-connections
  if [ -d $keep ] || [ ! -d $from ]; then return 0; fi
  rm -rf $keep.new
  install -d -m 700 $keep.new
  find $from -maxdepth 1 -xtype f ! -name '.*' -exec cp -p -t $keep.new {} + || busy "厂商的网络配置没能完整备份"
  mv $keep.new $keep
}

# A return that still starts what ran before the last takeover stops here.
systemctl stop rlark-teleoperation 2>/dev/null || true
must_read_codes
took="codes $(since)"
if ! teleoperation_ended; then
  end_teleoperation
  took="$took, teleoperation ended $(since) (n=$n), "
  must_read_codes
  took="${took}codes $(since)"
fi
remove_cpu_shield
keep_network
if has "$driver"; then echo "power=ready"; elif has "$motors"; then echo "power=powered"; else echo "power=off"; fi
echo "took=$took"
echo "busy="

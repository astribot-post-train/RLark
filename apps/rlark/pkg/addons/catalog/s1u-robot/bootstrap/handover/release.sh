#!/bin/sh
# Gives the x86 back to its vendor: run by RLark, as root. The kubelet, its container runtime and every container stop,
# the host is as the vendor made it, and the node's components stay on the disk for resume.sh. The robot's motors and
# driver are not touched: it goes on as it is. While somebody uses the robot it changes nothing and prints busy=<why>.
set -eu
for mark in /run/rlark/in-use/*; do
  case $mark in */vendor|*'*') ;; *) echo "busy=机器人在用（${mark##*/}：$(head -c 120 "$mark")）"; exit 0 ;; esac
done
if [ -e /run/rlark/s1u/claim ]; then echo "busy=有任务占用着机器人"; exit 0; fi
systemctl disable --quiet --now kubelet 2>/dev/null || true
# In every hierarchy: a process can be out of one's tree of Pods and in another's.
containers() { for tree in /sys/fs/cgroup/*/kubepods.slice; do find "$tree" -name cgroup.procs -exec cat {} + 2>/dev/null; done | sort -u; }
named() { while read -r pid; do echo "$pid $(cat "/proc/$pid/comm" 2>/dev/null) $(awk '/^State/ {print $2}' "/proc/$pid/status" 2>/dev/null) $(grep -E 'cpuset|name=systemd' "/proc/$pid/cgroup" 2>/dev/null | cut -c1-90 | tr '\n' ' ')"; done | tr '\n' ';'; }
# Two seconds to end by themselves (the power service stops a pose somebody holds), then by force.
kill -TERM $(containers) 2>/dev/null || true
n=0
while pids=$(containers) && [ -n "$pids" ] && [ $n -lt 50 ]; do
  [ $n -lt 20 ] || kill -KILL $pids 2>/dev/null || true
  n=$((n + 1))
  sleep 0.1
done
[ -z "$(containers)" ] || { echo "busy=有容器停不掉：$(containers | head -5 | named)"; exit 0; }
systemctl disable --quiet --now containerd-fleet 2>/dev/null || true
# The vendor's teleoperation shields all CPUs, which fails while a kubelet's cpusets hold any. A container's processes
# leave its cpuset a moment after they ended.
cpusets=/sys/fs/cgroup/cpuset/kubepods.slice
n=0
while [ -d $cpusets ] && [ $n -lt 50 ]; do
  find $cpusets -depth -type d -exec rmdir {} \; 2>/dev/null || true
  n=$((n + 1))
  [ ! -d $cpusets ] || sleep 0.1
done
if [ -d $cpusets ]; then
  echo "busy=集群的 CPU 分组还在（$(find $cpusets -type d | wc -l) 个）"
  exit 0
fi
[ ! -x /usr/local/sbin/rlark-s1u-profile ] || /usr/local/sbin/rlark-s1u-profile park
keep=/var/lib/rlark/handover/system-connections
if [ -d $keep ]; then
  cp -p $keep/* /etc/NetworkManager/system-connections/ 2>/dev/null || true
  rm -rf $keep
fi
rm -f /var/lib/station/wg/restart-owner
# The vendor's teleoperation again, as it ran before the takeover: the page's own messages, the VR driver first and the
# teleoperation once that has reported. On its own, past this script's end: RLark does not wait for it.
kept=/var/lib/rlark/handover/teleoperation
if [ -e $kept ]; then
  cat > /run/rlark-teleoperation.sh <<'SCRIPT'
vendor() {
  python3 -c 'import json, sys, urllib.request as web
web.urlopen(web.Request("http://192.168.0.10:5141/msg", data=json.dumps({"msg_id": sys.argv[1], "data": {"start": sys.argv[2] == "true"}}).encode(), headers={"Content-Type": "application/json"}), timeout=5).read()' "$1" "$2"
}
reported() {
  timeout 5 bash -c 'source /opt/ros/noetic/setup.bash; export ROS_MASTER_URI=http://192.168.0.10:11311
exec rostopic echo -n1 /astribot_error_code/multi_error_code' 2>/dev/null | grep -Eq "(^|[\",' ])15[0-9]0[0-9]{4}"
}
kept=/var/lib/rlark/handover/teleoperation
if grep -q vr $kept; then
  vendor vr_start_vr_driver true
  n=0
  until reported || [ $n -ge 15 ]; do n=$((n + 1)); sleep 1; done
fi
if grep -q teleoperation $kept; then vendor vr_start_teleop_driver true; fi
rm -f $kept
SCRIPT
  systemctl reset-failed rlark-teleoperation 2>/dev/null || true
  systemd-run --quiet --collect --unit rlark-teleoperation /bin/sh /run/rlark-teleoperation.sh
fi
printf 'd /run/rlark/in-use 0755\nf /run/rlark/in-use/vendor 0644 - - - the vendor holds this machine\n' > /etc/tmpfiles.d/rlark-held.conf
systemd-tmpfiles --create /etc/tmpfiles.d/rlark-held.conf
echo "busy="

#!/bin/sh
# Gives the x86 back to its vendor: run by RLark, as root. The kubelet, its container runtime and every container stop,
# the host is as the vendor made it, and the node's components stay on the disk for resume.sh. The robot's motors and
# driver are not touched: it goes on as it is. While somebody uses the robot it changes nothing and prints busy=<why>.
set -eu
busy() { echo "busy=$1"; exit 0; }

refuse_while_in_use() {
  for mark in /run/rlark/in-use/*; do
    case $mark in */vendor|*'*') ;; *) busy "机器人在用（${mark##*/}：$(head -c 120 "$mark")）" ;; esac
  done
  if [ -e /run/rlark/s1u/claim ]; then busy "有任务占用着机器人"; fi
}
# wait_until TENTHS COMMAND: whether COMMAND comes to hold before n, the tenths of a second waited, is TENTHS.
wait_until() {
  until "$2"; do
    [ $n -lt "$1" ] || return 1
    n=$((n + 1))
    sleep 0.1
  done
}
# In every hierarchy: a process can be out of one's tree of Pods and in another's.
containers() {
  find /sys/fs/cgroup/*/kubepods.slice -name cgroup.procs -exec cat {} + 2>/dev/null | sort -u
}
# The processes on stdin by pid, name, state and cgroups, for the message of what could not be stopped.
named() {
  while read -r pid; do
    printf '%s %s %s %s;' "$pid" "$(cat "/proc/$pid/comm" 2>/dev/null)" \
      "$(awk '/^State/ {print $2}' "/proc/$pid/status" 2>/dev/null)" \
      "$(grep -E 'cpuset|name=systemd' "/proc/$pid/cgroup" 2>/dev/null | cut -c1-90 | tr '\n' ' ')"
  done
}
power_service_ended() { ! pgrep -f '[/]s1u/device/power_service[.]py' >/dev/null; }
containers_ended() { [ -z "$(containers)" ]; }
kill_containers() { containers_ended || { kill -KILL $(containers) 2>/dev/null; return 1; }; }
# To end by themselves: the power service once it has stopped a home movement (at most 8 s, at once without one), the
# others within two seconds; then by force.
stop_containers() {
  kill -TERM $(containers) 2>/dev/null || true
  n=0
  wait_until 90 power_service_ended || true
  n=0
  wait_until 20 containers_ended || wait_until 50 kill_containers || busy "有容器停不掉：$(containers | head -5 | named)"
}
# The vendor's teleoperation shields all CPUs, which fails while a kubelet's cpusets hold any. A container's processes
# leave its cpuset a moment after they ended.
remove_cpusets() {
  find $cpusets -depth -type d -exec rmdir {} \; 2>/dev/null || true
  [ ! -d $cpusets ]
}
free_cpus() {
  cpusets=/sys/fs/cgroup/cpuset/kubepods.slice n=0
  wait_until 50 remove_cpusets || busy "集群的 CPU 分组还在（$(find $cpusets -type d | wc -l) 个）"
}
# The machine's network as idle.sh kept it: one connection that cannot be written does not keep the others from theirs,
# and the kept files go only once all are back. rmdir is for nothing kept, where the pattern matches no file.
restore_network() {
  keep=/var/lib/rlark/handover/system-connections
  [ -d $keep ] || return 0
  if rmdir $keep 2>/dev/null || cp -p $keep/* /etc/NetworkManager/system-connections/; then rm -rf $keep; fi
}
# Marked as the vendor's, now and on every boot.
hold_for_vendor() {
  cat > /etc/tmpfiles.d/rlark-held.conf <<'HELD'
d /run/rlark/in-use 0755
f /run/rlark/in-use/vendor 0644 - - - the vendor holds this machine
HELD
  systemd-tmpfiles --create /etc/tmpfiles.d/rlark-held.conf
}

refuse_while_in_use
systemctl disable --quiet --now kubelet 2>/dev/null || true
stop_containers
systemctl disable --quiet --now containerd-fleet 2>/dev/null || true
free_cpus
[ ! -x /usr/local/sbin/rlark-s1u-profile ] || /usr/local/sbin/rlark-s1u-profile park
restore_network
rm -f /var/lib/station/wg/restart-owner
hold_for_vendor
echo "busy="

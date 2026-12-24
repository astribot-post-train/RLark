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
# In every hierarchy: a process can be out of one's tree of Pods and in another's.
containers() {
  for tree in /sys/fs/cgroup/*/kubepods.slice; do find "$tree" -name cgroup.procs -exec cat {} + 2>/dev/null; done | sort -u
}
# The processes on stdin by pid, name, state and cgroups, for the message of what could not be stopped.
named() {
  while read -r pid; do
    printf '%s %s %s %s;' "$pid" "$(cat "/proc/$pid/comm" 2>/dev/null)" \
      "$(awk '/^State/ {print $2}' "/proc/$pid/status" 2>/dev/null)" \
      "$(grep -E 'cpuset|name=systemd' "/proc/$pid/cgroup" 2>/dev/null | cut -c1-90 | tr '\n' ' ')"
  done
}
# To end by themselves: the power service once it has stopped a home movement (at most 8 s, at once without one), the
# others within two seconds; then by force.
stop_containers() {
  kill -TERM $(containers) 2>/dev/null || true
  n=0
  while pgrep -f '[/]s1u/device/power_service[.]py' >/dev/null && [ $n -lt 90 ]; do
    n=$((n + 1))
    sleep 0.1
  done
  n=0
  while pids=$(containers) && [ -n "$pids" ] && [ $n -lt 50 ]; do
    [ $n -lt 20 ] || kill -KILL $pids 2>/dev/null || true
    n=$((n + 1))
    sleep 0.1
  done
  [ -z "$(containers)" ] || busy "有容器停不掉：$(containers | head -5 | named)"
}
# The vendor's teleoperation shields all CPUs, which fails while a kubelet's cpusets hold any. A container's processes
# leave its cpuset a moment after they ended.
remove_cpusets() {
  cpusets=/sys/fs/cgroup/cpuset/kubepods.slice
  n=0
  while [ -d $cpusets ] && [ $n -lt 50 ]; do
    find $cpusets -depth -type d -exec rmdir {} \; 2>/dev/null || true
    n=$((n + 1))
    [ ! -d $cpusets ] || sleep 0.1
  done
  [ ! -d $cpusets ] || busy "集群的 CPU 分组还在（$(find $cpusets -type d | wc -l) 个）"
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
  printf 'd /run/rlark/in-use 0755\nf /run/rlark/in-use/vendor 0644 - - - the vendor holds this machine\n' > /etc/tmpfiles.d/rlark-held.conf
  systemd-tmpfiles --create /etc/tmpfiles.d/rlark-held.conf
}

refuse_while_in_use
systemctl disable --quiet --now kubelet 2>/dev/null || true
stop_containers
systemctl disable --quiet --now containerd-fleet 2>/dev/null || true
remove_cpusets
[ ! -x /usr/local/sbin/rlark-s1u-profile ] || /usr/local/sbin/rlark-s1u-profile park
restore_network
rm -f /var/lib/station/wg/restart-owner
hold_for_vendor
echo "busy="

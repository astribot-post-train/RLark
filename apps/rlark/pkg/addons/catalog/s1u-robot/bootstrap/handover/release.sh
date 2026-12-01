#!/bin/sh
# Takes the node profile back on the x86: the host is as the vendor made it from its next boot (restart.sh). Run by
# RLark, as root, once the node has left its cluster.
set -eu
[ ! -x /usr/local/sbin/rlark-s1u-profile ] || /usr/local/sbin/rlark-s1u-profile uninstall
keep=/var/lib/rlark/handover/system-connections
if [ -d $keep ]; then
  cp -p $keep/* /etc/NetworkManager/system-connections/ 2>/dev/null || true
  rm -rf $keep
fi
rm -f /etc/kubernetes/kubelet.conf.d/90-rlark-cgroup-v1.conf

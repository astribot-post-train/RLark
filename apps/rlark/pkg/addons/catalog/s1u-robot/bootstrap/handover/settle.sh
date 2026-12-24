#!/bin/sh
# The first takeover of a robot: kubelet runs with the node profile once s1u-robot has written it (its containers keep
# running, the robot's motors and driver are not touched). Run by RLark on the x86, as root; prints wait=<why> until
# then.
set -eu
if grep -q '"policyName":"static"' /var/lib/kubelet/cpu_manager_state 2>/dev/null; then echo "wait="; exit 0; fi
if [ ! -e /etc/kubernetes/kubelet.conf.d/50-rlark-s1u.conf ]; then echo "wait=节点规格还没装上"; exit 0; fi
systemctl restart kubelet
echo "wait=kubelet 正按节点规格重启"

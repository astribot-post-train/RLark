#!/bin/sh
# The way back from a kubelet that was not confirmed: the node's old one, from KEEP. The timer
# that upgrade-kubelet.sh arms runs it from the directory WATCH, with the settings KUBE_VERSION, FROM,
# KEEP, BIN, WATCH and WATCHDOG before it; it needs neither the API nor the process that armed it.
. /var/lib/rlark/bootstrap/lib.sh
journalctl -u kubelet --no-pager --since "-5min" > "$KEEP/kubelet-failed.log" 2>&1
restore_kubelet_binaries "$KEEP" "$BIN"
cp -a "$KEEP/kubelet/config.yaml" "$KEEP/kubelet/kubeadm-flags.env" /var/lib/kubelet/
systemctl disable --now "$WATCHDOG.timer"
systemctl restart kubelet
# Once, and the outcome is left here: nothing tries again.
state="NOT healthy 2 min after its start either (journalctl -u kubelet): the node needs a person"
if wait_for 60 2 kubelet_healthy; then state=healthy; fi
echo "$(date "+%F %T") the kubelet of $KUBE_VERSION was not confirmed; back on $FROM, whose kubelet is $state" > "$WATCH/restored"
[ "$state" = healthy ]

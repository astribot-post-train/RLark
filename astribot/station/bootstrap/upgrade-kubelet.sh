#!/bin/sh
# upgrade.sh, PHASE=kubelet: the node's kubelet and kubectl replaced, with a watchdog that
# puts the old ones back unless the upgrade is confirmed. Sourced by upgrade.sh.

WATCHDOG=rlark-kube-upgrade-watchdog
# disarm: the watchdog goes, and the kubelet the node runs now stays.
disarm() {
  systemctl disable --now $WATCHDOG.timer >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/$WATCHDOG.timer /etc/systemd/system/$WATCHDOG.service "$WATCH/restore.sh"
  systemctl daemon-reload
}

phase_kubelet() {
  if [ "$from" = "$KUBE_VERSION" ]; then
    stamp "the kubelet is already $KUBE_VERSION"
    return 0
  fi
  # kubectl is replaced where the node has one; none is given to a node without.
  if [ ! -e "$keep/bin/kubelet" ]; then
    install -d "$keep/bin"
    cp -a "$BIN/kubelet" "$keep/bin/"
    if [ -e "$BIN/kubectl" ]; then cp -a "$BIN/kubectl" "$keep/bin/"; fi
  fi
  replace_binary "$B/bin/kubelet" "$BIN/kubelet"
  preflight=$(cgroup_v1)
  if [ -n "$preflight" ]; then
    stamp "this node runs cgroup v1: the kubelet of $KUBE_VERSION is told to start on it ($CGROUP_V1_CONF)"
  fi
  if [ -e "$keep/bin/kubectl" ]; then replace_binary "$B/bin/kubectl" "$BIN/kubectl"; fi
  arm_watchdog
  systemctl restart kubelet
  if ! wait_for 60 2 kubelet_healthy; then
    # No reason to wait for the timer: the same way back, now.
    systemctl start $WATCHDOG.service || true
    if [ -e /etc/rlark/node-install ]; then
      as_node annotate node "$node" --overwrite \
        "rlark.io/node-install-state=the kubelet of $KUBE_VERSION did not start; back on $from" >/dev/null 2>&1 || true
    fi
    grep -v -E 'Failed to ensure lease|Unable to register node|node .* not found' "$keep/kubelet-failed.log" | tail -15 >&2
    fail "the kubelet of $KUBE_VERSION was not healthy 2 min after its start; its log is $keep/kubelet-failed.log. $(cat "$WATCH/restored")"
  fi
  stamp "kubelet $(kubelet_version "$BIN/kubelet") healthy"
}

# arm_watchdog: the way back needs neither the kubelet, nor the API, nor this
# process. It survives a reboot (the timer then counts anew).
arm_watchdog() {
  install -d "$WATCH"
  rm -f "$WATCH/restored"
  cat > "$WATCH/restore.sh" <<RESTORE
#!/bin/sh
# Written by upgrade.sh before the kubelet of $KUBE_VERSION was started: back to $from.
. $B/lib.sh
journalctl -u kubelet --no-pager --since "-5min" > "$keep/kubelet-failed.log" 2>&1
restore_kubelet_binaries "$keep" "$BIN"
cp -a "$keep/kubelet/config.yaml" "$keep/kubelet/kubeadm-flags.env" /var/lib/kubelet/
systemctl disable --now $WATCHDOG.timer
systemctl restart kubelet
# Once, and the outcome is left here: nothing tries again.
state="NOT healthy 2 min after its start either (journalctl -u kubelet): the node needs a person"
if wait_for 60 2 kubelet_healthy; then state=healthy; fi
date "+%F %T the kubelet of $KUBE_VERSION was not confirmed; back on $from, whose kubelet is \$state" > "$WATCH/restored"
[ "\$state" = healthy ]
RESTORE
  cat > /etc/systemd/system/$WATCHDOG.service <<UNIT
[Unit]
Description=Back to the kubelet of $from unless the upgrade to $KUBE_VERSION is confirmed
[Service]
Type=oneshot
ExecStart=/bin/sh $WATCH/restore.sh
UNIT
  cat > /etc/systemd/system/$WATCHDOG.timer <<UNIT
[Timer]
OnActiveSec=${WATCHDOG_SECONDS:-600}
AccuracySec=1
[Install]
WantedBy=timers.target
UNIT
  systemctl daemon-reload
  systemctl enable $WATCHDOG.timer >/dev/null 2>&1
  systemctl restart $WATCHDOG.timer
  stamp "watchdog set: back on $from in ${WATCHDOG_SECONDS:-600} s unless confirmed"
}

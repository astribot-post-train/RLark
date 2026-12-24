MODULES_FILE=/etc/modules-load.d/rlark-node-kernel.conf SYSCTL_FILE=/etc/sysctl.d/91-rlark-node-kernel.conf
entries() { echo "$SYSCTLS" | tr ';' '\n' | grep '='; }
held() {
  for module in $MODULES; do h grep -q "^$module " /proc/modules || return 1; done
  entries | while IFS='=' read -r key value; do [ "$(h sysctl -n "$key")" = "$value" ] || exit 1; done
}
apply() {
  for module in $MODULES; do h modprobe "$module" || return 1; done
  printf '%s\n' $MODULES | h sh -c "cat > $MODULES_FILE" &&
    entries | sed 's/=/ = /' | h sh -c "cat > $SYSCTL_FILE" &&
    h sysctl -q -p "$SYSCTL_FILE"
}
# A node that shuts down also ends the Pod: the files stay for its next boot. They go only while systemd
# says that the node is up (late in a shutdown it does not answer).
ended() {
  if h systemctl is-system-running | grep -qxE 'running|degraded|starting'; then
    h rm -f "$MODULES_FILE" "$SYSCTL_FILE"
    log "$MODULES_FILE and $SYSCTL_FILE removed"
  fi
  exit 0
}
hold() {
  # Not ready yet at the start: the files are written whatever the running kernel already has.
  if [ -f /tmp/ready ]; then
    held && return
    log "a value was changed on the node, setting it again"
  fi
  apply && held || { log "not set, tried again in 60 s"; return 1; }
  log "modules: ${MODULES:-none}; sysctls: ${SYSCTLS:-none}"
}
trap ended TERM INT
keep 60 hold

# A join's line as a unit of the machine's systemd ($unit), which goes on when the Gateway's connection ends. The unit's
# log ($log) starts with the join it is of ($attempt_prefix$owner) and ends with the line's exit status ($exit_prefix).

# unit_state says whether the unit runs, and the last line of its log.
unit_state() {
  systemctl is-active -q "$unit" && echo active=yes
  echo "last=$(tail -n 1 "$log" 2>/dev/null)"
}

# unit_receipts prints which joins the log is of, and the UIDs of the Nodes the installer made ($node_uid_prefix).
unit_receipts() {
  grep -E "^($attempt_prefix|$node_uid_prefix)" "$log" || true
}

# start_unit starts $command as the unit. The log of an earlier join goes first, and the attempt header tells this one's
# from a log that survives all the same.
start_unit() {
  rm -f "$log" && systemd-run --unit="$unit" --collect --quiet /bin/sh -c \
    "exec >$log 2>&1; printf '%s\\n' '$attempt_prefix$owner'; ($command); echo \"$exit_prefix\$?\""
}

# follow_unit prints the log from its start until the unit has ended.
follow_unit() {
  tail -n +1 -F "$log" 2>/dev/null &
  follower=$!
  while systemctl is-active -q "$unit"; do sleep 1; done
  sleep 1
  kill "$follower"
}

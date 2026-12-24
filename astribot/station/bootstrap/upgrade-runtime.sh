#!/bin/sh
# upgrade.sh, PHASE=runtime: containerd-fleet at the bundle's version. Sourced by upgrade.sh.

phase_runtime() {
  local bundled running newest binary
  bundled=$("$B/bin/containerd" --version | awk '{print $3}' | sed 's/^v//')
  running=$("/proc/$(socket_pid "$SOCKET")/exe" --version | awk '{print $3}' | sed 's/^v//')
  newest=$(printf '%s\n%s\n' "$bundled" "$running" | sort -V | tail -1)
  if [ "$running" = "$newest" ]; then
    stamp "the kubelet runs on containerd $running ($SOCKET), not older than the bundle's $bundled: kept"
    return 0
  fi
  # A machine's own containerd stays: it may hold what the machine needs of
  # it (the NVIDIA runtime of a GPU node), and the kubelet runs on it.
  if [ "$SOCKET" != $OWN_SOCKET ]; then
    stamp "the kubelet runs on the machine's containerd $running ($SOCKET): kept"
    return 0
  fi
  install -d /opt/rlark/bin
  for binary in containerd containerd-shim-runc-v2 ctr runc; do
    replace_binary "$B/bin/$binary" "/opt/rlark/bin/$binary"
  done
  # KillMode=process: the shims, and with them the containers, go on.
  systemctl restart containerd-fleet
  retry 60 2 "containerd-fleet does not answer 2 min after its restart: journalctl -u containerd-fleet" \
    /opt/rlark/bin/ctr -a $OWN_SOCKET version
  stamp "containerd-fleet $running -> $bundled; its containers went on running"
}

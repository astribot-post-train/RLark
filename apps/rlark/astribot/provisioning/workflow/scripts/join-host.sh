# What a join does on its machine, after host-claim.sh. $marker.identity binds the host to the join's cluster and node
# ($join_identity).
tunnel_document=/etc/rlark/station/bootstrap.json

fail() {
  echo "$1" >&2
  exit 1
}

kubelet_credentials() {
  [ -e /etc/kubernetes/kubelet.conf ] || [ -e /etc/kubernetes/bootstrap-kubelet.conf ]
}

host_unused() {
  [ ! -e /etc/systemd/system/rlark-station-gateway.service ] && [ ! -e "$tunnel_document" ] &&
    ! kubelet_credentials && [ ! -e /etc/kubernetes/admin.conf ]
}

verify_identity() {
  [ "$(cat "$marker.identity")" = "$join_identity" ] || fail 'host belongs to a different SSH join identity'
}

remember_identity() {
  [ ! -e "$marker.identity" ] || verify_identity
  (umask 077; printf '%s\n' "$join_identity" > "$marker.identity")
}

claim_tunnel() {
  claim_host
  remember_identity
  start_tunnel
}

require_no_control_plane() {
  [ ! -e /etc/kubernetes/admin.conf ] && [ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ] &&
    [ ! -d /var/lib/rlark/control-plane ] ||
    fail 'the historical SSH host still has a Kubernetes installation'
}

# require_idle_installer MESSAGE: no join runs on the machine.
require_idle_installer() {
  state=$(systemctl show rlark-join -p ActiveState --value)
  case "$state" in
    inactive|failed) ;;
    *) fail "$1" ;;
  esac
}

# verify_worker_identity: a worker left on the host is this join's only when it was joined for the same cluster and node.
verify_worker_identity() {
  if [ -f "$marker.identity" ]; then
    verify_identity
  elif kubelet_credentials; then
    refuse ownership_missing 'residual Kubernetes worker has no matching SSH join identity'
  fi
}

reset_worker() {
  kubelet_credentials || return 0
  socket=$(sed -n 's|.*--container-runtime-endpoint=\(unix://[^ "]*\).*|\1|p' /var/lib/kubelet/kubeadm-flags.env 2>/dev/null || true)
  test -x /opt/rlark/bin/kubeadm
  systemctl stop kubelet
  /opt/rlark/bin/kubeadm reset --force ${socket:+--cri-socket "$socket"}
  ! kubelet_credentials || fail 'kubeadm reset left the Kubernetes credentials of the worker'
}

# clear_tunnel takes away the tunnel a join started on the machine. A worker left there is reset only when the Gateway
# has seen its Node absent (may_reset_worker).
clear_tunnel() {
  begin_clear
  require_idle_installer 'SSH join is still active on the host'
  require_no_control_plane
  if kubelet_credentials; then
    [ "$may_reset_worker" = yes ] ||
      refuse worker_credentials 'host still has Kubernetes credentials; use a verified node removal'
    verify_worker_identity
    reset_worker
  fi
  finish_clear
}

# A takeover claims a host that claim_host refuses, for one that joins again: its marker names an earlier attempt, or it
# has none (joined by a code, or as a scanned robot). The Gateway checks what inspect_takeover prints against the
# member's API, and claim_takeover finds the same under the lock.

# worker_identity prints the node's name, the digest of the worker's API server and public CA, by which the claim sees
# that neither changed since the inspection, and the server; never its join token or client keys. The installer's
# join.yaml names the node; a worker installed without one is named by its kubelet's certificate.
worker_identity() {
  if [ -f "$marker.identity" ]; then
    verify_identity
  elif kubelet_credentials; then
    refuse ownership_missing 'residual Kubernetes worker has no matching SSH join identity'
  fi
}

reset_worker() {
  kubelet_credentials || return 0
  socket=$(sed -n 's|.*--container-runtime-endpoint=\(unix://[^ "]*\).*|\1|p' /var/lib/kubelet/kubeadm-flags.env 2>/dev/null || true)
  test -x /opt/rlark/bin/kubeadm
  systemctl stop kubelet
  /opt/rlark/bin/kubeadm reset --force ${socket:+--cri-socket "$socket"}
  ! kubelet_credentials || fail 'kubeadm reset left the Kubernetes credentials of the worker'
}

# clear_tunnel takes away the tunnel a join started on the machine. A worker left there is reset only when the Gateway
# has seen its Node absent (may_reset_worker).
clear_tunnel() {
  begin_clear
  require_idle_installer 'SSH join is still active on the host'
  require_no_control_plane
  if kubelet_credentials; then
    [ "$may_reset_worker" = yes ] ||
      refuse worker_credentials 'host still has Kubernetes credentials; use a verified node removal'
    verify_worker_identity
    reset_worker
  fi
  finish_clear
}

# A takeover claims a host that claim_host refuses, for one that joins again: its marker names an earlier attempt, or it
# has none (joined by a code, or as a scanned robot). The Gateway checks what inspect_takeover prints against the
# member's API, and claim_takeover finds the same under the lock.

# worker_identity prints the node's name, the digest of the worker's API server and public CA, by which the claim sees that
# neither changed since the inspection, and the server; never its join token or client keys. The installer's join.yaml names the node; a worker installed without one is named by its kubelet's
# certificate.
worker_identity() {
  config=/etc/kubernetes/kubelet.conf
  [ -f "$config" ] || config=/etc/kubernetes/bootstrap-kubelet.conf
  name=$(sed -n '/^nodeRegistration:$/,/^[^ ]/{s/^  name: "\([^"]*\)"$/\1/p;}' "$bootstrap/join.yaml" 2>/dev/null || true)
  [ -n "$name" ] || name=$(openssl x509 -noout -subject -in /var/lib/kubelet/pki/kubelet-client-current.pem 2>/dev/null |
    sed -n 's/.*CN *= *system:node:\([^,/]*\).*/\1/p' || true)
  ca=$(/opt/rlark/bin/kubectl --kubeconfig "$config" config view --raw --minify -o 'jsonpath={.clusters[0].cluster.certificate-authority-data}')
  server=$(/opt/rlark/bin/kubectl --kubeconfig "$config" config view --raw --minify -o 'jsonpath={.clusters[0].cluster.server}')
  [ -n "$name" ] && [ -n "$ca" ] && [ -n "$server" ] || return 1
  digest=$({ printf '%s\n' "$server"; printf '%s' "$ca" | base64 -d; } | sha256sum)
  printf '%s/%s/%s' "$name" "${digest%% *}" "$server"
}

# digest_of FILE: of its text without the final newlines, as the Gateway reads it.
digest_of() {
  text=$(cat "$1")
  digest=$(printf '%s' "$text" | sha256sum)
  echo "${digest%% *}"
}

marker_digest() {
  if [ -e "$marker" ]; then digest_of "$marker"; else digest_of /dev/null; fi
}

# inspect_takeover prints the worker's identity (when a worker is left without a join identity), the digest of the
# marker, and the tunnel document.
inspect_takeover() {
  lock_host
  require_no_control_plane
  require_idle_installer 'the historical SSH host still has an active installer'
  if [ ! -e "$marker.identity" ] && kubelet_credentials; then
    worker=$(worker_identity)
    printf 'worker=%s\n' "$worker"
  else
    verify_worker_identity
  fi
  marker_digest
  cat "$tunnel_document"
}

claim_takeover() {
  lock_host
  require_no_control_plane
  require_idle_installer 'the historical SSH host still has an active installer'
  if [ -n "$inspected_worker" ]; then
    [ ! -e "$marker.identity" ] && [ "$(worker_identity)" = "$inspected_worker" ] ||
      fail 'historical worker identity changed while verifying its ownership'
  else
    verify_worker_identity
  fi
  [ "$(marker_digest)" = "$inspected_marker" ] || fail 'historical tunnel owner changed while verifying its identity'
  [ "$(digest_of "$tunnel_document")" = "$inspected_document" ] || fail 'historical tunnel changed while verifying its identity'
  reset_worker
  rm -f "$marker.node" "$marker.identity"
  write_marker "$owner"
  remember_identity
}

start_takeover() {
  claim_takeover
  start_tunnel
}

# clear_takeover: clear_tunnel takes the lock again and rechecks the owner, so the claim's lock is released first.
clear_takeover() {
  claim_takeover
  flock -u 8
  clear_tunnel
}

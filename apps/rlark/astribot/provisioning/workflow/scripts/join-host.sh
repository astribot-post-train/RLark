# What a join does on its machine, after host-claim.sh. $marker.identity binds the host to the join's cluster and node
# ($join_identity).
# The Gateway (node_join_takeover.go) goes on from the reason a function refuses with:
#   claim_tunnel  installation_artifacts -> inspect_takeover, then start_takeover
#   clear_tunnel  worker_credentials     -> clear_tunnel again, with may_reset_worker=yes
#   clear_tunnel  ownership_missing      -> inspect_takeover, then clear_takeover
# Between the two it asks the member's API whether the join's Node is gone, and whose worker inspect_takeover printed.
tunnel_document=/etc/rlark/station/bootstrap.json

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
  ! control_plane_left || fail 'the SSH host still has a Kubernetes installation'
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

# reset_worker takes what kubeadm made of a worker off the host. The runtime socket is read by runtime_endpoint of the
# installer on the host, in a subshell: its lib.sh has a fail of its own. An older installer has the function in lib.sh
# and no lib-runtime.sh, and sh ends the subshell at a file that is not there.
reset_worker() {
  kubelet_credentials || return 0
  socket=$( (. "$bootstrap/lib.sh"; [ ! -e "$bootstrap/lib-runtime.sh" ] || . "$bootstrap/lib-runtime.sh"
    runtime_endpoint) 2>/dev/null || true)
  test -x /opt/rlark/bin/kubeadm
  systemctl stop kubelet
  /opt/rlark/bin/kubeadm reset --force ${socket:+--cri-socket "unix://$socket"}
  ! kubelet_credentials || fail 'kubeadm reset left the Kubernetes credentials of the worker'
}

# clear_tunnel takes away the tunnel a join started on the machine. A worker left there is reset only when the Gateway
# has seen its Node absent ($may_reset_worker is yes).
clear_tunnel() {
  begin_clear
  clear_claimed_host
}

# clear_claimed_host is the clear of a host whose lock is held and which the join owns.
clear_claimed_host() {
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
# has none (joined by a code, or as a scanned robot).

# worker_identity prints the node's name, the digest of the worker's API server and public CA, by which the claim sees
# that neither changed since the inspection, and the server; never its join token or client keys. The installer's
# join.yaml names the node; a worker installed without one is named by its kubelet's certificate.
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

digest_of() {
  digest=$(sha256sum "$1")
  echo "${digest%% *}"
}

# marker_digest is empty for a host without a marker.
marker_digest() {
  [ ! -e "$marker" ] || digest_of "$marker"
}

# residual_worker prints the identity of a worker that is left without a join identity, and nothing for any other host.
residual_worker() {
  if [ ! -e "$marker.identity" ] && kubelet_credentials; then
    worker_identity
  else
    verify_worker_identity
  fi
}

hold_earlier_host() {
  lock_host
  require_no_control_plane
  require_idle_installer 'the SSH host still has an active installer'
}

# inspect_takeover prints the worker's identity (when a worker is left without a join identity), and the
# digests of the marker and of the tunnel document.
inspect_takeover() {
  hold_earlier_host
  worker=$(residual_worker)
  [ -z "$worker" ] || printf 'worker=%s\n' "$worker"
  marker_found=$(marker_digest)
  document_found=$(digest_of "$tunnel_document")
  printf '%s\n' "marker_digest=$marker_found" "document_digest=$document_found"
}

# claim_takeover takes the host as inspected ($inspected_worker, $inspected_marker, $inspected_document).
claim_takeover() {
  hold_earlier_host
  worker=$(residual_worker)
  [ "$worker" = "$inspected_worker" ] || fail 'the identity of the earlier worker changed while verifying its ownership'
  [ "$(marker_digest)" = "$inspected_marker" ] || fail 'the owner of the earlier tunnel changed while verifying its identity'
  [ "$(digest_of "$tunnel_document")" = "$inspected_document" ] || fail 'the earlier tunnel changed while verifying its identity'
  reset_worker
  rm -f "$marker.identity"
  write_marker "$owner"
  remember_identity
}

start_takeover() {
  claim_takeover
  start_tunnel
}

clear_takeover() {
  claim_takeover
  clear_claimed_host
}

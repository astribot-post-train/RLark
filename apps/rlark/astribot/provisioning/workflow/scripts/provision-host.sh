# What the making of a cluster does on its machine, the control plane's host, after host-claim.sh. A marker alone can
# survive an unrelated reinstall, so $marker.cluster also records the UID of the host's kube-system namespace.
journal=/var/lib/rlark/control-plane

host_unused() {
  [ ! -d "$journal" ] &&
    [ ! -e /etc/kubernetes/admin.conf ] && [ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ] &&
    [ ! -e /etc/systemd/system/rlark-station-gateway.service ] && [ ! -e /etc/rlark/station/bootstrap.json ]
}

# native_cluster_uid reads the UID of the host's Kubernetes installation.
native_cluster_uid() {
  timeout 15 "$bootstrap/bin/kubectl" --kubeconfig /etc/kubernetes/admin.conf get namespace kube-system -o jsonpath='{.metadata.uid}'
}

# bind_installer names the making in the installer's own directory before the installer starts: one that stops half way
# is this making's to undo.
bind_installer() {
  lock_host
  verify_owner
  install -d "$journal"
  printf '%s\n' "$owner" > "$journal/provision-uid"
}

# record_host_cluster records the UID of the host's cluster once the installer has completed it: a kubeadm init that is
# started over makes another.
record_host_cluster() {
  lock_host
  verify_owner
  if [ ! -e "$journal/initialized" ]; then
    echo 'the installer has made no complete cluster' >&2
    exit 1
  fi
  native=$(native_cluster_uid)
  test -n "$native"
  if [ -e "$marker.cluster" ]; then
    test "$(cat "$marker.cluster")" = "$native"
  else
    (umask 077; printf '%s\n' "$native" > "$marker.cluster")
  fi
}

# verify_host_cluster refuses a control plane that is not the making's: one of another UID than recorded, or without a
# record one that is complete or that no installer of this making began.
verify_host_cluster() {
  if [ -s "$marker.cluster" ]; then
    native=$(native_cluster_uid)
    test -n "$native"
    test "$native" = "$(cat "$marker.cluster")"
  elif [ -e /etc/kubernetes/admin.conf ] || [ -e /etc/kubernetes/manifests/kube-apiserver.yaml ] || [ -d "$journal" ]; then
    if [ -e "$journal/initialized" ] || [ ! -s "$journal/provision-uid" ] || [ "$(cat "$journal/provision-uid")" != "$owner" ]; then
      echo 'the control-plane installer journal is not bound to this attempt' >&2
      exit 1
    fi
  fi
}

# stop_installer stops an installer that still runs because its stage was cut off, leaving out this script and the
# shells it runs under.
stop_installer() {
  mine=" "
  p=$$
  while [ "$p" -gt 1 ]; do
    mine="$mine$p "
    p=$(awk '{print $4}' "/proc/$p/stat")
  done
  for p in $(pgrep -f 'control-plane\.sh|station-bootstrap control-plane' || true); do
    case "$mine" in
      *" $p "*) ;;
      *) kill "$p" 2>/dev/null || true ;;
    esac
  done
  pkill -x kubeadm || true
}

# clear_host undoes what a making did on its machine: the control plane its installer made (the undo refuses while other
# nodes are in its cluster, and keeps a last snapshot), and the tunnel. An installer that stopped before it changed
# Kubernetes has nothing to undo and leaves its directory, which would keep the host from being claimed again.
clear_host() {
  begin_clear
  verify_host_cluster
  stop_installer
  if [ -x "$bootstrap/station-bootstrap" ] && [ -d "$journal" ]; then
    (cd "$bootstrap" && ./station-bootstrap control-plane undo)
    [ -d "$journal/old-cluster" ] || rm -rf "$journal"
  fi
  finish_clear
}

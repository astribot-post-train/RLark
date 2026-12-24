package workflow

import (
	"strings"
	"text/template"

	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
)

// The scripts a making or a join runs on its machine to claim it, set it up and put it back. A host is held by one
// attempt at a time: the marker file names it (owner), under the marker's lock. A marker alone can survive an
// unrelated reinstall, so a control plane's host also records the UID of its kube-system namespace.
const (
	provisionHostMarker  = "/var/lib/rlark/cluster-provision.uid"
	joinTunnelHostMarker = "/var/lib/rlark/node-join-tunnel.uid"
	legacyTunnelConfig   = "/etc/rlark/station/bootstrap.json"
)

// hostScriptParams are the values a script is rendered with; each is shell-quoted where it is used.
type hostScriptParams struct {
	// Owner is the UID of the making or join that holds the host.
	Owner string
	// Identity is a join's "<cluster>/<node>".
	Identity string
	// ResetWorker lets clearing a join's tunnel reset a worker left on the host, once its Node is proven absent.
	ResetWorker bool
	// MarkerDigest, DocumentDigest and Worker are what authorizing a historical tunnel read: they must still hold
	// when it is claimed.
	MarkerDigest, DocumentDigest, Worker string
}

var hostScripts = template.Must(template.New("host").
	Funcs(template.FuncMap{"quote": nodessh.Quote, "bootstrapDir": func() string { return provisioning.BootstrapDir }}).
	Parse(hostScriptsText))

// hostScript renders the named script; the templates are fixed, so rendering cannot fail.
func hostScript(name string, params hostScriptParams) string {
	var out strings.Builder
	if err := hostScripts.ExecuteTemplate(&out, name, params); err != nil {
		panic(err)
	}
	return out.String()
}

const hostScriptsText = `
{{- define "provision-unused"}}[ ! -d /var/lib/rlark/control-plane ] &&
  [ ! -e /etc/kubernetes/admin.conf ] && [ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ] &&
  [ ! -e /etc/systemd/system/rlark-station-gateway.service ] && [ ! -e /etc/rlark/station/bootstrap.json ]{{end}}

{{- define "join-unused"}}[ ! -e /etc/systemd/system/rlark-station-gateway.service ] &&
  [ ! -e /etc/rlark/station/bootstrap.json ] && [ ! -e /etc/kubernetes/kubelet.conf ] &&
  [ ! -e /etc/kubernetes/bootstrap-kubelet.conf ] &&
  [ ! -e /etc/kubernetes/admin.conf ]{{end}}

{{- /* lock takes the host's marker lock, held until the script ends or unlocks fd 8. */}}
{{- define "lock"}}
install -d /var/lib/rlark
exec 8>"$marker.lock"
flock -x 8
{{end}}

{{- /* claim makes the attempt the host's owner, if the host is its already or holds no installation. */}}
{{- define "claim"}}set -eu
owner={{quote .Owner}}
test -n "$owner"
{{- template "lock"}}host_unused() {
  {{if .Identity}}{{template "join-unused"}}{{else}}{{template "provision-unused"}}{{end}}
}
if [ -e "$marker" ]; then
  saved=$(cat "$marker")
  case "$saved" in
    "$owner") ;;
    *)
      host_unused || { printf '%s\n' 'reason=installation_artifacts' 'host belongs to another attempt and still has installation artifacts' >&2; exit 1; }
      rm -f "$marker.cluster" "$marker.node" "$marker.identity"
      (umask 077; printf '%s\n' "$owner" > "$marker");;
  esac
else
  host_unused || { printf '%s\n' 'reason=installation_artifacts' 'host has installation artifacts without a matching ownership record' >&2; exit 1; }
  (umask 077; printf '%s\n' "$owner" > "$marker")
fi
{{end}}

{{- /* verify-owner stops a clear that has been done, and refuses a host another attempt holds. */}}
{{- define "verify-owner"}}
if [ -f "$marker" ] && [ "$(cat "$marker")" = "cleared-$owner" ]; then
  echo cleared=yes
  exit 0
fi
if [ ! -f "$marker" ] || [ "$(cat "$marker")" != "$owner" ]; then
  printf '%s\n' 'reason=ownership_missing' 'host has no matching ownership record' >&2
  exit 1
fi
{{end}}

{{- /* allow-unclaimed: an attempt can fail before claiming the host; with nothing present its clear is a no-op. */}}
{{- define "allow-unclaimed"}}
if [ ! -e "$marker" ]; then
  if {{if .Identity}}{{template "join-unused"}}{{else}}{{template "provision-unused"}}{{end}}; then
    echo cleared=yes
    exit 0
  fi
fi
{{end}}

{{- define "finish-clear"}}
rm -f "$marker.cluster"
printf 'cleared-%s\n' "$owner" > "$marker"
echo cleared=yes
{{end}}

{{- /* native_cluster_uid reads the UID of the host's Kubernetes installation. */}}
{{- define "read-host-cluster"}}
native_cluster_uid() {
  timeout 15 {{bootstrapDir}}/bin/kubectl --kubeconfig /etc/kubernetes/admin.conf get namespace kube-system -o jsonpath='{.metadata.uid}'
}
{{end}}

{{- define "verify-provision-host-cluster"}}
if [ -s "$marker.cluster" ]; then
  native=$(native_cluster_uid)
  test -n "$native"
  test "$native" = "$(cat "$marker.cluster")"
elif [ -e /etc/kubernetes/admin.conf ] || [ -e /etc/kubernetes/manifests/kube-apiserver.yaml ] || [ -d /var/lib/rlark/control-plane ]; then
  journal=/var/lib/rlark/control-plane
  if [ -e "$journal/initialized" ] || [ ! -s "$journal/provision-uid" ] || [ "$(cat "$journal/provision-uid")" != "$owner" ]; then
    echo 'the control-plane installer journal is not bound to this attempt' >&2
    exit 1
  fi
fi
{{end}}

{{- define "claim-provision-host"}}marker=` + provisionHostMarker + `
{{template "claim" .}}{{end}}

{{- /* bind-provision-installer names the making in the installer's own directory before the installer starts: one that
stops half way is this making's to undo. */}}
{{- define "bind-provision-installer"}}set -eu
owner={{quote .Owner}}
marker=` + provisionHostMarker + `
{{- template "lock"}}{{template "verify-owner"}}
install -d /var/lib/rlark/control-plane
printf '%s\n' "$owner" > /var/lib/rlark/control-plane/provision-uid
{{end}}

{{- define "record-provision-host-cluster"}}set -eu
owner={{quote .Owner}}
marker=` + provisionHostMarker + `
{{- template "lock"}}{{template "verify-owner"}}{{template "read-host-cluster"}}
[ -e /var/lib/rlark/control-plane/initialized ] || { echo 'the installer has made no complete cluster' >&2; exit 1; }
native=$(native_cluster_uid)
test -n "$native"
if [ -e "$marker.cluster" ]; then
  test "$(cat "$marker.cluster")" = "$native"
else
  (umask 077; printf '%s\n' "$native" > "$marker.cluster")
fi
{{end}}

{{- /* clear-provision-host undoes what a making did on its machine: the control plane its installer made (which
refuses while other nodes are in its cluster, and keeps a last snapshot), and the tunnel. An installer still running
there is one whose stage was cut off: it is stopped first, leaving out this script and the shells it runs under. The
machine keeps its tunnel key and the installer: a making that starts over finds the same machine. */}}
{{- define "clear-provision-host"}}set -eu
owner={{quote .Owner}}
marker=` + provisionHostMarker + `
{{- template "lock"}}{{template "allow-unclaimed" .}}{{template "verify-owner"}}{{template "read-host-cluster"}}{{template "verify-provision-host-cluster"}}B={{bootstrapDir}}
mine=" "; p=$$; while [ "$p" -gt 1 ]; do mine="$mine$p "; p=$(awk '{print $4}' /proc/$p/stat); done
for p in $(pgrep -f 'control-plane\.sh|station-bootstrap control-plane' || true); do
  case "$mine" in *" $p "*) ;; *) kill "$p" 2>/dev/null || true ;; esac
done
pkill -x kubeadm || true
if [ -x $B/station-bootstrap ] && [ -d /var/lib/rlark/control-plane ]; then
  (cd $B && ./station-bootstrap control-plane undo)
  # An installer that stopped before it changed Kubernetes has nothing to undo and leaves its directory, which would
  # keep the host from being claimed again.
  [ -d /var/lib/rlark/control-plane/old-cluster ] || rm -rf /var/lib/rlark/control-plane
fi
systemctl disable --now rlark-station-gateway >/dev/null 2>&1 || true
rm -f /etc/systemd/system/rlark-station-gateway.service /etc/rlark/station/bootstrap.json /var/lib/station/wg/last-applied.json
ip link del st-wg0 2>/dev/null || true
systemctl daemon-reload
{{- template "finish-clear"}}{{end}}

{{- /* tunnel puts the tunnel document the SiteNetwork published for the node (stdin) where the installer reads it,
and starts the site tunnel on it; run again, it changes nothing. */}}
{{- /* tunnel starts the machine's tunnel from the declared document. One left from an earlier member of the machine
runs on the documents computed for that member (its address too), the agent's and station-gateway's copy beside its
key, which it prefers to the declared one, and its interface keeps that address beside a new one: they go, and the
tunnel starts again. The stage runs before the cluster's own network agent writes one. */}}
{{- define "tunnel"}}set -eu
umask 077
cat > /etc/rlark/station/bootstrap.json
rm -f /run/station-network/config.json /var/lib/station/wg/last-applied.json
! systemctl is-active -q rlark-station-gateway || systemctl stop rlark-station-gateway
! ip link show st-wg0 >/dev/null 2>&1 || ip link del st-wg0
{{bootstrapDir}}/station-bootstrap tunnel 2>&1
{{end}}

{{- /* remember-identity binds the join's host to its cluster and node. */}}
{{- define "remember-identity"}}
if [ -e "$marker.identity" ]; then
  [ "$(cat "$marker.identity")" = "$join_identity" ] ||
    { echo 'host belongs to a different SSH join identity' >&2; exit 1; }
fi
(umask 077; printf '%s\n' "$join_identity" > "$marker.identity")
{{end}}

{{- define "claim-join-tunnel"}}marker=` + joinTunnelHostMarker + `
{{template "claim" .}}
join_identity={{quote .Identity}}
{{- template "remember-identity"}}{{template "tunnel"}}{{end}}

{{- define "detached-join-host"}}
[ ! -e /etc/kubernetes/admin.conf ] &&
[ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ] &&
[ ! -d /var/lib/rlark/control-plane ] ||
  { echo 'the historical SSH host still has a Kubernetes installation' >&2; exit 1; }
state=$(systemctl show rlark-join -p ActiveState --value)
case "$state" in
  inactive|failed) ;;
  *) echo 'the historical SSH host still has an active installer' >&2; exit 1;;
esac
{{end}}

{{- /* A residual worker installation is eligible only for the same cluster and node recorded under the marker lock. */}}
{{- define "worker-identity"}}
if [ -f "$marker.identity" ]; then
  [ "$(cat "$marker.identity")" = "$join_identity" ] ||
    { echo 'host belongs to a different SSH join identity' >&2; exit 1; }
elif [ -e /etc/kubernetes/kubelet.conf ] || [ -e /etc/kubernetes/bootstrap-kubelet.conf ]; then
  printf '%s\n' 'reason=ownership_missing' 'residual Kubernetes worker has no matching SSH join identity' >&2; exit 1
fi
{{end}}

{{- define "reset-worker"}}
if [ -e /etc/kubernetes/kubelet.conf ] || [ -e /etc/kubernetes/bootstrap-kubelet.conf ]; then
  socket=$(sed -n 's|.*--container-runtime-endpoint=\(unix://[^ "]*\).*|\1|p' /var/lib/kubelet/kubeadm-flags.env 2>/dev/null || true)
  test -x /opt/rlark/bin/kubeadm
  systemctl stop kubelet
  /opt/rlark/bin/kubeadm reset --force ${socket:+--cri-socket "$socket"}
  [ ! -e /etc/kubernetes/kubelet.conf ] && [ ! -e /etc/kubernetes/bootstrap-kubelet.conf ]
fi
{{end}}

{{- /* clear-join-tunnel takes away the tunnel a join started on the machine; its key and the installer stay, so that a
join that starts over finds the same machine. A worker left on the host is reset only with ResetWorker. */}}
{{- define "clear-join-tunnel"}}set -eu
owner={{quote .Owner}}
join_identity={{quote .Identity}}
{{- if .ResetWorker}}
reset_worker=yes{{end}}
marker=` + joinTunnelHostMarker + `
{{- template "lock"}}{{template "allow-unclaimed" .}}{{template "verify-owner"}}
state=$(systemctl show rlark-join -p ActiveState --value)
case "$state" in
  inactive|failed) ;;
  *) echo 'SSH join is still active on the host' >&2; exit 1;;
esac
{{- template "detached-join-host"}}
if [ -e /etc/kubernetes/kubelet.conf ] || [ -e /etc/kubernetes/bootstrap-kubelet.conf ]; then
  [ "${reset_worker:-}" = yes ] ||
    { printf '%s\n' 'reason=worker_credentials' 'host still has Kubernetes credentials; use a verified node removal' >&2; exit 1; }
  {{template "worker-identity"}}{{template "reset-worker"}}
fi
systemctl disable --now rlark-station-gateway >/dev/null 2>&1 || true
rm -f /etc/systemd/system/rlark-station-gateway.service /etc/rlark/station/bootstrap.json /var/lib/station/wg/last-applied.json
ip link del st-wg0 2>/dev/null || true
systemctl daemon-reload
{{- template "finish-clear"}}{{end}}

{{- /* Hosts joined before the join-tunnel marker existed hold a tunnel and no marker. The historical bundle recorded
the node's name in join.yaml; legacy_worker_identity prints it and the digest of the worker's API server and public
CA, never its join token or client keys. */}}
{{- define "read-legacy-worker"}}
legacy_worker_identity() {
  config=/etc/kubernetes/kubelet.conf
  [ -f "$config" ] || config=/etc/kubernetes/bootstrap-kubelet.conf
  # The installer's join.yaml names the node; a worker installed without one is named by its kubelet's certificate.
  name=$(sed -n '/^nodeRegistration:$/,/^[^ ]/{s/^  name: "\([^"]*\)"$/\1/p;}' {{bootstrapDir}}/join.yaml 2>/dev/null || true)
  [ -n "$name" ] || name=$(openssl x509 -noout -subject -in /var/lib/kubelet/pki/kubelet-client-current.pem 2>/dev/null |
    sed -n 's/.*CN *= *system:node:\([^,/]*\).*/\1/p' || true)
  ca=$(/opt/rlark/bin/kubectl --kubeconfig "$config" config view --raw --minify -o 'jsonpath={.clusters[0].cluster.certificate-authority-data}')
  server=$(/opt/rlark/bin/kubectl --kubeconfig "$config" config view --raw --minify -o 'jsonpath={.clusters[0].cluster.server}')
  [ -n "$name" ] && [ -n "$ca" ] && [ -n "$server" ] || return 1
  digest=$({ printf '%s\n' "$server"; printf '%s' "$ca" | base64 -d; } | sha256sum)
  printf '%s/%s/%s' "$name" "${digest%% *}" "$server"
}
{{end}}

{{- define "prior-marker"}}
if [ -e "$marker" ]; then record=$(cat "$marker"); else record=; fi
marker_sha=$(printf '%s' "$record" | sha256sum)
{{end}}

{{- /* inspect-legacy-tunnel prints the worker's identity (when a worker is left without a join identity), the
digest of the marker and the tunnel document, for authorizeLegacyTunnel to check. */}}
{{- define "inspect-legacy-tunnel"}}set -eu
marker=` + joinTunnelHostMarker + `
join_identity={{quote .Identity}}
{{- template "lock"}}{{template "detached-join-host"}}{{template "read-legacy-worker"}}{{template "prior-marker"}}
if [ ! -e "$marker.identity" ] && { [ -e /etc/kubernetes/kubelet.conf ] || [ -e /etc/kubernetes/bootstrap-kubelet.conf ]; }; then
  worker=$(legacy_worker_identity)
  printf 'worker=%s\n' "$worker"
else
{{template "worker-identity"}}
fi
printf '%s\n' "${marker_sha%% *}"; cat ` + legacyTunnelConfig + `
{{end}}

{{- /* claim-legacy-tunnel takes the historical tunnel over for the join, if the marker, the document and the worker
are still what authorizeLegacyTunnel checked. */}}
{{- define "claim-legacy-tunnel"}}set -eu
marker=` + joinTunnelHostMarker + `
join_identity={{quote .Identity}}
{{- template "lock"}}{{template "detached-join-host"}}
{{- if .Worker}}{{template "read-legacy-worker"}}
[ ! -e "$marker.identity" ] &&
[ "$(legacy_worker_identity)" = {{quote .Worker}} ] ||
  { echo 'historical worker identity changed while verifying its ownership' >&2; exit 1; }
{{else}}{{template "worker-identity"}}{{end}}
{{- template "prior-marker"}}
[ "${marker_sha%% *}" = {{quote .MarkerDigest}} ] ||
  { echo 'historical tunnel owner changed while verifying its identity' >&2; exit 1; }
current=$(cat ` + legacyTunnelConfig + `)
sum=$(printf '%s' "$current" | sha256sum)
[ "${sum%% *}" = {{quote .DocumentDigest}} ] ||
  { echo 'historical tunnel changed while verifying its identity' >&2; exit 1; }
{{- template "reset-worker"}}
rm -f "$marker.node" "$marker.identity"
(umask 077; printf '%s\n' {{quote .Owner}} > "$marker")
{{- template "remember-identity"}}{{end}}

{{- define "start-legacy-tunnel"}}{{template "claim-legacy-tunnel" .}}
{{template "tunnel"}}{{end}}

{{- /* The clear script takes the lock again and rechecks the owner: the claim's lock is released first. */}}
{{- define "clear-legacy-tunnel"}}{{template "claim-legacy-tunnel" .}}
flock -u 8
{{template "clear-join-tunnel" .}}{{end}}
`

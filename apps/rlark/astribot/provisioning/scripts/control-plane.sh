# Makes the machine the cluster's control plane, over the tunnel that start_tunnel (host-claim.sh) started from the node's
# document; run again, the installer goes on where it stopped. The installer's settings are exported before this.
set -eu
umask 077
cd "$bootstrap"
./station-bootstrap control-plane 2>&1
K="$bootstrap/bin/kubectl --kubeconfig /etc/kubernetes/admin.conf"
$K wait --for=condition=Ready "node/$NODE_NAME" --timeout=300s >/dev/null || true
$K get node "$NODE_NAME" -o jsonpath='ready={.status.conditions[?(@.type=="Ready")].status}{"\n"}'

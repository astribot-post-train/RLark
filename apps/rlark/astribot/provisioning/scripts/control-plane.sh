# Puts the tunnel document the SiteNetwork published for the node (stdin) where the installer reads it, and makes the
# machine the cluster's control plane; run again, the installer goes on where it stopped. The installer's settings are
# exported before this.
set -eu
umask 077
cat > /etc/rlark/station/bootstrap.json
cd "$bootstrap"
./station-bootstrap control-plane 2>&1
K="$bootstrap/bin/kubectl --kubeconfig /etc/kubernetes/admin.conf"
$K wait --for=condition=Ready "node/$NODE_NAME" --timeout=300s >/dev/null || true
$K get node "$NODE_NAME" -o jsonpath='ready={.status.conditions[?(@.type=="Ready")].status}{"\n"}'

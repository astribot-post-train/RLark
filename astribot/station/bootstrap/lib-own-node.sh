#!/bin/sh
# This machine as a node: its name, its kubelet's credentials, and what its Node says it was installed from.
# Sourced after lib.sh by install.sh, control-plane.sh and upgrade.sh.

# as_node: kubectl with the credentials of this node's kubelet.
as_node() { kubectl --kubeconfig /etc/kubernetes/kubelet.conf "$@"; }
# node_name: the name this machine has as a node: its kubelet's --hostname-override, else the hostname.
node_name() {
  sed -n "s/.*--hostname-override=\([^ \"']*\).*/\1/p" \
    /var/lib/kubelet/kubeadm-flags.env /etc/default/kubelet /etc/sysconfig/kubelet 2>/dev/null | head -1 | grep . ||
    hostname | tr '[:upper:]' '[:lower:]'
}

# install_spec DIGEST: what a node is installed from, the bundle's tag and the digest of the
# site settings: the same on every node of a kind.
install_spec() { echo "$(cat "$B/tag").$1"; }
settings_digest() { printf '%s' "$1" | sha256sum | cut -c1-12; }
# node_install SETTINGS STATE: the node's annotations: the spec and the state ("ok" or a short reason). The digest
# stays on the node for the upgrade, which changes the bundle and not the settings.
node_install() {
  install -d /etc/rlark
  local digest; digest=$(settings_digest "$1")
  echo "$digest" > /etc/rlark/node-install
  annotate_install "$NODE_NAME" "rlark.io/node-install-spec=$(install_spec "$digest")" \
    "rlark.io/node-install-state=$2" "rlark.io/node-volumes=${NODE_VOLUMES:-}"
}
# annotate_install NODE ANNOTATION...: a node the installer did not make declares nothing.
annotate_install() { [ ! -e /etc/rlark/node-install ] || as_node annotate node "$@" --overwrite >/dev/null; }

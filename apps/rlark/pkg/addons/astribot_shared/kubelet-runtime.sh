# The runtime is the one this node's kubelet is configured with, read from the host's kubelet files; a container node
# has none and gets containerd's own.
endpoint=$(sed -n 's/.*--container-runtime-endpoint=\([^ "]*\).*/\1/p' /host/var/lib/kubelet/kubeadm-flags.env 2>/dev/null | head -n 1)
[ -n "$endpoint" ] || endpoint=$(sed -n 's/^containerRuntimeEndpoint: *//p' /host/var/lib/kubelet/config.yaml 2>/dev/null | tr -d "\"'")
runtime=$(basename "$(dirname "${endpoint:-unix:///run/containerd/containerd.sock}")")
config=/host/etc/$runtime/config.toml
stamp=$(date -u +%Y%m%dT%H%M%SZ)
# back_up_config ADDON: the config as it is, kept beside it as $backup.
back_up_config() {
  backup=$config.$1.$stamp
  cp -p "$config" "$backup"
}
# The runtime on its changed config; one that does not start gets $backup back, and the script ends.
restart_runtime() {
  nsenter -t 1 -m -u -i -n -p -- systemctl restart "$runtime" ||
    { cp -p "$backup" "$config"; echo "cannot restart $runtime; its config is restored"; exit 1; }
}

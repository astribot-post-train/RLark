# The runtime of this node's kubelet: its flag, which an installation of kubeadm before 1.34 has alone, else its config
# file, else (a container node has neither file) the kubelet's own default.
endpoint=$(sed -n -e 's/.*--container-runtime-endpoint=\([^ "]*\).*/\1/p' -e 's/^containerRuntimeEndpoint: *//p' \
  /host/var/lib/kubelet/kubeadm-flags.env /host/var/lib/kubelet/config.yaml 2>/dev/null | head -n 1 | tr -d "\"'")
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

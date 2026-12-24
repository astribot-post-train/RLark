# The runtime is the one this node's kubelet is configured with, read from the host's kubelet files; a container node
# has none and gets containerd's own.
endpoint=$(sed -n 's/.*--container-runtime-endpoint=\([^ "]*\).*/\1/p' /host/var/lib/kubelet/kubeadm-flags.env 2>/dev/null | head -n 1)
[ -n "$endpoint" ] || endpoint=$(sed -n 's/^containerRuntimeEndpoint: *//p' /host/var/lib/kubelet/config.yaml 2>/dev/null | tr -d "\"'")
runtime=$(basename "$(dirname "${endpoint:-unix:///run/containerd/containerd.sock}")")
config=/host/etc/$runtime/config.toml

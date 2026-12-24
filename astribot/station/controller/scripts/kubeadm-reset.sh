# Takes what kubeadm made of a node off the machine. It ends node-reset.sh and
# stale-node-reset.sh. With STOP_KUBELET it first stops a kubelet that may still
# run. A control plane is never reset.
[ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ] || exit 1
socket=$(sed -n 's|.*--container-runtime-endpoint=\(unix://[^ "]*\).*|\1|p' /var/lib/kubelet/kubeadm-flags.env 2>/dev/null)
[ -z "${STOP_KUBELET:-}" ] || systemctl stop kubelet 2>/dev/null || true
kubeadm reset --force ${socket:+--cri-socket "$socket"}
rm -rf /etc/cni/net.d/*

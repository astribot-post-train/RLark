# Resets a machine whose node was removed while it could not be reached.
# A control plane is never reset.
set -eu
PATH=/opt/rlark/bin:$PATH
[ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ]
socket=$(sed -n 's|.*--container-runtime-endpoint=\(unix://[^ "]*\).*|\1|p' /var/lib/kubelet/kubeadm-flags.env 2>/dev/null)
systemctl stop kubelet 2>/dev/null || true
kubeadm reset --force ${socket:+--cri-socket "$socket"}
rm -rf /etc/cni/net.d/*

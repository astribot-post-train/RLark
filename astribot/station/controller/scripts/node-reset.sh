# Waits until the kubelet has reported the pod that started this done, and
# resets with the kubeadm and the container runtime the node was joined with
# (an installer's in /opt/rlark/bin, or the machine's own).
sleep 10
PATH=/opt/rlark/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
[ ! -e /etc/kubernetes/manifests/kube-apiserver.yaml ] || exit 1
socket=$(sed -n 's|.*--container-runtime-endpoint=\(unix://[^ "]*\).*|\1|p' /var/lib/kubelet/kubeadm-flags.env 2>/dev/null)
kubeadm reset --force ${socket:+--cri-socket "$socket"}
rm -rf /etc/cni/net.d/*

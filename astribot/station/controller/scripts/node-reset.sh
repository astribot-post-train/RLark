# Waits until the kubelet has reported the pod that started this done, and
# resets (kubeadm-reset.sh) with the kubeadm and the container runtime the node
# was joined with (an installer's in /opt/rlark/bin, or the machine's own).
sleep 10
PATH=/opt/rlark/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

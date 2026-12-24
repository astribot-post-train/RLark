# Resets (kubeadm-reset.sh) a machine whose node was removed while it could not
# be reached: its kubelet may still run.
set -eu
PATH=/opt/rlark/bin:$PATH
STOP_KUBELET=true

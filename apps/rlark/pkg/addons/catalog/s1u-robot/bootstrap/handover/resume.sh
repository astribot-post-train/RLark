#!/bin/sh
# RLark takes over a robot that kept its node's components (release.sh): run by RLark on the x86, as root, after idle.sh,
# with POWER the state the robot is in. Prints gone=<why> when the machine does not have them any more.
set -eu
flags=/var/lib/kubelet/kubeadm-flags.env
for path in /etc/kubernetes/kubelet.conf /var/lib/kubelet/pki/kubelet-client-current.pem /usr/local/sbin/rlark-s1u-profile $flags; do
  [ -e "$path" ] || { echo "gone=$path"; exit 0; }
done
# The node registers with the power RLark wants of it, so the power service never finds it without.
sed -i -E "s/,rlark\.io\/robot-power=[^,\"' ]*//; s/(--node-labels=[^\"' ]*)/\1,rlark.io\/robot-power=$POWER/" $flags
grep -q "rlark.io/robot-power=$POWER" $flags || { echo "gone=--node-labels in $flags"; exit 0; }
rm -f /etc/tmpfiles.d/rlark-held.conf /run/rlark/in-use/vendor
systemctl enable --quiet kubelet containerd-fleet rlark-s1u-profile.service
systemctl start containerd-fleet
systemctl start --no-block kubelet rlark-s1u-profile.service
echo "gone="

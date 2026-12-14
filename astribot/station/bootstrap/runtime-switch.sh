#!/bin/sh
# Switches the node's kubelet from its old runtime ($OLD_UNIT, $OLD) to
# containerd-fleet ($FLEET, $BUNDLED) and restores the old runtime if the
# kubelet is not healthy after 2 min. Invoked by upgrade-runtime.sh.
set -u
. /var/lib/rlark/bootstrap/lib.sh
cp -a /var/lib/kubelet/kubeadm-flags.env /var/lib/kubelet/config.yaml "$KEEP/"
[ ! -e /var/lib/kubelet/instance-config.yaml ] || cp -a /var/lib/kubelet/instance-config.yaml "$KEEP/"
systemctl stop kubelet
sed -i "s#unix://$OLD#unix://$FLEET#" /var/lib/kubelet/kubeadm-flags.env
sed -i "s#^containerRuntimeEndpoint:.*#containerRuntimeEndpoint: unix://$FLEET#" /var/lib/kubelet/config.yaml
[ ! -e /var/lib/kubelet/instance-config.yaml ] || sed -i "s#^containerRuntimeEndpoint:.*#containerRuntimeEndpoint: \"unix://$FLEET\"#" /var/lib/kubelet/instance-config.yaml
for id in $("$OLD_CTR" -a "$OLD" -n k8s.io tasks ls -q); do "$OLD_CTR" -a "$OLD" -n k8s.io tasks kill -a -s SIGKILL "$id" 2>/dev/null; done
sleep 2
for id in $("$OLD_CTR" -a "$OLD" -n k8s.io containers ls -q); do "$OLD_CTR" -a "$OLD" -n k8s.io tasks delete -f "$id" >/dev/null 2>&1; "$OLD_CTR" -a "$OLD" -n k8s.io containers delete "$id" >/dev/null 2>&1; done
stamp "the Kubernetes containers of $OLD_UNIT stopped"
systemctl start kubelet
if wait_for 60 2 kubelet_healthy; then
  kubectl --kubeconfig /etc/kubernetes/kubelet.conf annotate node "$NODE" --overwrite "kubeadm.alpha.kubernetes.io/cri-socket=unix://$FLEET" >/dev/null || stamp "could not set the cri-socket annotation of $NODE"
  # The way back to the old kubelet (watchdog, rollback) stays on containerd-fleet.
  sed -i "s#unix://$OLD#unix://$FLEET#" "$KEEP/kubelet/kubeadm-flags.env"
  sed -i "s#^containerRuntimeEndpoint:.*#containerRuntimeEndpoint: unix://$FLEET#" "$KEEP/kubelet/config.yaml"
  [ -z "$DISABLE" ] || systemctl disable --now "$OLD_UNIT" >/dev/null 2>&1
  stamp "the kubelet runs on containerd-fleet $BUNDLED; $OLD_UNIT $RETIRED"
  date > "$WATCH/runtime-switched"
  exit 0
fi
journalctl -u kubelet --no-pager --since "-3min" > "$KEEP/kubelet-runtime-failed.log" 2>&1
systemctl stop kubelet
cp -a "$KEEP/kubeadm-flags.env" "$KEEP/config.yaml" /var/lib/kubelet/
[ ! -e "$KEEP/instance-config.yaml" ] || cp -a "$KEEP/instance-config.yaml" /var/lib/kubelet/
systemctl start kubelet
stamp "the kubelet was not healthy on containerd-fleet 2 min after its start ($KEEP/kubelet-runtime-failed.log): back on $OLD_UNIT"
exit 1

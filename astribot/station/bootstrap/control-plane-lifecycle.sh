#!/bin/sh
# control-plane.sh lifecycle commands: handover, resume, undo. Sourced by control-plane.sh.

# held: the control plane's static pods are taken from the kubelet, or given
# back. What was running is ended either way: nothing of a control plane
# that is handed over goes on beside the one that takes its place.
handover() {
  initialized || fail "this machine is not a control plane made by this installer"
  [ ! -e "$S/handed-over" ] || { echo "Nothing to do: handed over $(cat "$S/handed-over"). The last snapshot is in $(cat "$S/snapshot-dir")."; exit 0; }
  SOCKET=$(cat "$S/socket")
  install -d "$S/held"
  # No more writes: the API, and what writes through it. etcd answers on.
  for component in kube-apiserver kube-controller-manager kube-scheduler; do [ ! -e $K/manifests/$component.yaml ] || mv $K/manifests/$component.yaml "$S/held/"; done
  retry 90 2 "the API server has not stopped after 3 min: journalctl -u kubelet. \"control-plane resume\" starts the control plane again" ports_closed 6443
  stamp "the API is stopped: nothing is written any more"
  /opt/rlark/bin/rlark-etcd-snapshot > "$S/last-snapshot" 2>&1 || fail "the last etcd snapshot: $(cat "$S/last-snapshot"). \"control-plane resume\" starts the API again"
  systemctl disable --now rlark-etcd-snapshot.timer >/dev/null 2>&1
  [ ! -e $K/manifests/etcd.yaml ] || mv $K/manifests/etcd.yaml "$S/held/"
  retry 90 2 "etcd has not stopped after 3 min: journalctl -u kubelet. \"control-plane resume\" starts the control plane again" ports_closed 2379
  # The node's other pods end too: the cluster starts them where it goes on.
  systemctl disable --now kubelet >/dev/null 2>&1
  CTR=$(ctr_of "$SOCKET")
  for task in $("$CTR" -a "$SOCKET" -n k8s.io tasks ls -q); do "$CTR" -a "$SOCKET" -n k8s.io tasks kill -s SIGKILL "$task" >/dev/null 2>&1 || true; done
  date '+%F %T' > "$S/handed-over"
  stamp "handed over. The last snapshot: $(cat "$S/last-snapshot")"
  address=$(tunnel_address | head -1)
  if [ -n "${SUCCESSOR:-}" ]; then
    printf '[Unit]\nDescription=The last snapshot of this control plane, for the node %s that takes over\nAfter=rlark-station-gateway.service\n[Service]\nExecStart=%s snapshot-serve %s:6444 %s %s %s\nRestart=always\nRestartSec=2\n[Install]\nWantedBy=multi-user.target\n' \
      "$SUCCESSOR" "$B/station-bootstrap" "$address" "$SUCCESSOR" "$(cat "$S/snapshot-dir")" $K/pki > /etc/systemd/system/rlark-control-plane-handover.service
    systemctl daemon-reload
    systemctl enable --now rlark-control-plane-handover >/dev/null 2>&1 || fail "the snapshot is not served: journalctl -u rlark-control-plane-handover"
    echo "Done. Next: run the installer on $SUCCESSOR with FROM_CONTROL_PLANE=$address, and give $(cat "$S/name") the tunnel address of $SUCCESSOR in the site network (SiteNetwork, names). This machine keeps everything until \"control-plane undo\"; \"control-plane resume\" takes up here again."
  else
    echo "Done. Next: carry $(cat "$S/snapshot-dir") (the snapshots and pki.tar; root only) to the machine that takes over, give $(cat "$S/name") its tunnel address in the site network (SiteNetwork, names), and run the installer there with FROM_SNAPSHOT. This machine keeps everything until \"control-plane undo\"; \"control-plane resume\" takes up here again."
  fi
}

resume() {
  # A handover that stopped halfway holds the static pods too.
  [ -e "$S/handed-over" ] || [ -n "$(ls -A "$S/held" 2>/dev/null)" ] || fail "this control plane was not handed over"
  name=$(cat "$S/name")
  [ -z "$(named_elsewhere)" ] || fail "the site network gives $(cat "$S/name") to another machine ($(named_elsewhere)): the nodes look for the control plane there. Give the name back first (SiteNetwork, names)"
  systemctl disable --now rlark-control-plane-handover >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/rlark-control-plane-handover.service
  mv "$S"/held/*.yaml $K/manifests/
  systemctl enable --now kubelet >/dev/null 2>&1
  systemctl enable --now rlark-etcd-snapshot.timer >/dev/null 2>&1
  rm -f "$S/handed-over"
  retry 150 2 "the API does not answer after 5 min: journalctl -u kubelet" adm get --raw /readyz
  stamp "the control plane is running again, as it was when it was handed over"
  echo "Done."
}

undo() {
  [ -e "$S/leaving" ] || [ -e "$S/left" ] || [ -e "$S/init-started" ] || { stamp "no control plane was made on this machine by this installer: nothing to undo"; exit 0; }
  SOCKET=$(cat "$S/socket")
  keep=/var/backups/rlark-control-plane/removed-$(date +%Y%m%d%H%M%S)
  name=$(cat "$S/name" 2>/dev/null || true)
  # Its nodes have their control plane elsewhere when this one was handed
  # over, or when the site network gives the name to another machine.
  if initialized && [ ! -e "$S/handed-over" ] && [ -z "$(named_elsewhere)" ]; then
    NODE_NAME=$(sed -n 's/.* node=//p' "$S/cluster")
    adm get --raw /readyz >/dev/null 2>&1 || fail "the API of this control plane does not answer, so it cannot be seen whether other nodes are in its cluster: start it first (systemctl start kubelet)"
    others=$(adm get nodes -o name | grep -v "^node/$NODE_NAME\$" | tr '\n' ' ')
    [ -z "$others" ] || fail "other nodes are in this cluster ($others): they would be left without a control plane. Move them to another cluster first"
  fi
  install -d -m 700 "$keep"
  if initialized && [ -e "$S/handed-over" ]; then
    (umask 077 && tar -cpf "$keep/etc-kubernetes.tar" -C / etc/kubernetes)
    # A machine that was the cluster's control plane has no place to go back to.
    rm -rf "$OLD"
    stamp "kept in $keep: /etc/kubernetes; the last snapshot is in $(cat "$S/snapshot-dir")"
  elif initialized; then
    NODE_NAME=$(sed -n 's/.* node=//p' "$S/cluster")
    etcdctl "$NODE_NAME" snapshot save /var/lib/etcd/rlark-snapshot-removed.db >/dev/null 2>&1 || fail "etcd snapshot"
    mv /var/lib/etcd/rlark-snapshot-removed.db "$keep/etcd-snapshot.db"
    (umask 077 && tar -cpf "$keep/etc-kubernetes.tar" -C / etc/kubernetes)
    stamp "kept in $keep: /etc/kubernetes and a last snapshot of etcd"
  fi
  systemctl disable --now rlark-control-plane-handover >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/rlark-control-plane-handover.service
  systemctl disable --now rlark-etcd-snapshot.timer >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/rlark-etcd-snapshot.timer /etc/systemd/system/rlark-etcd-snapshot.service /opt/rlark/bin/rlark-etcd-snapshot
  kube_reset "$B/bin/kubeadm" "$SOCKET" "$keep/reset.log"
  rm -f $K/kubelet.conf.d/20-rlark-control-plane.conf
  hosts_name "" ""
  stamp "the control plane is removed"
  if [ -d "$OLD" ]; then
    restore_old_cluster
    node=$(node_name)
    retry 60 2 "the old kubelet is started with its old identity, but its cluster did not let it uncordon $node in 2 min: kubectl uncordon $node there" old uncordon "$node"
    stamp "back in the cluster this machine had left, as $node, schedulable"
  else
    systemctl disable kubelet >/dev/null 2>&1 || true
    systemctl daemon-reload
  fi
  # The snapshot taken from another control plane goes too: the next takeover waits for one of its own.
  rm -rf "$S" "$HANDOVER"
  echo "Done."
}

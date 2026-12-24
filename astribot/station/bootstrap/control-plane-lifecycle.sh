#!/bin/sh
# control-plane.sh lifecycle commands: handover, resume, undo. Sourced by control-plane.sh.

# handover: the control plane is stopped, and its last snapshot given to SUCCESSOR
# if one is named. Run again, it stops nothing, and gives the snapshot to the
# SUCCESSOR named now.
handover() {
  initialized || fail "this machine is not a control plane made by this installer"
  if [ -e "$S/handed-over" ]; then stamp "nothing to stop: handed over $(cat "$S/handed-over")"; else stop_control_plane; fi
  if [ -n "${SUCCESSOR:-}" ]; then
    serve_snapshot
    say_next "run the installer on $SUCCESSOR with FROM_CONTROL_PLANE=$ADDRESS, and give $(cat "$S/name") the tunnel" \
      "address of $SUCCESSOR in the site network (SiteNetwork, names)"
  else
    say_next "carry $(cat "$S/snapshot-dir") (the snapshots and pki.tar; root only) to the machine that takes over, give" \
      "$(cat "$S/name") its tunnel address in the site network (SiteNetwork, names), and run the installer there with" \
      "FROM_SNAPSHOT"
  fi
}
say_next() {
  echo "Done. Next: $*. This machine keeps everything until \"control-plane undo\"; \"control-plane resume\" takes up here" \
    "again."
}
# stop_control_plane: the control plane's static pods are taken from the kubelet ($S/held),
# a last snapshot is made, and what was running is ended: nothing of a control
# plane that is handed over goes on beside the one that takes its place.
stop_control_plane() {
  local socket back component ctr task
  socket=$(cat "$S/socket")
  back="\"control-plane resume\" starts the control plane again"
  install -d "$S/held"
  # No more writes: the API, and what writes through it. etcd answers on.
  for component in kube-apiserver kube-controller-manager kube-scheduler; do hold_pod $component; done
  retry 90 2 "the API server has not stopped after 3 min: journalctl -u kubelet. $back" ports_closed 6443
  stamp "the API is stopped: nothing is written any more"
  /opt/rlark/bin/rlark-etcd-snapshot > "$S/last-snapshot" 2>&1 ||
    fail "the last etcd snapshot: $(cat "$S/last-snapshot"). \"control-plane resume\" starts the API again"
  systemctl disable --now rlark-etcd-snapshot.timer >/dev/null 2>&1
  hold_pod etcd
  retry 90 2 "etcd has not stopped after 3 min: journalctl -u kubelet. $back" ports_closed 2379
  # The node's other pods end too: the cluster starts them where it goes on.
  systemctl disable --now kubelet >/dev/null 2>&1
  ctr=$(ctr_of "$socket")
  for task in $("$ctr" -a "$socket" -n k8s.io tasks ls -q); do
    "$ctr" -a "$socket" -n k8s.io tasks kill -s SIGKILL "$task" >/dev/null 2>&1 || true
  done
  date '+%F %T' > "$S/handed-over"
  stamp "handed over. The last snapshot: $(cat "$S/last-snapshot")"
}
# hold_pod COMPONENT: its static pod is taken from the kubelet.
hold_pod() { if [ -e "$K/manifests/$1.yaml" ]; then mv "$K/manifests/$1.yaml" "$S/held/"; fi; }
# serve_snapshot: the last snapshot and the cluster's keys, for SUCCESSOR's kubelet
# alone, from a service that a reboot starts again.
serve_snapshot() {
  cat > /etc/systemd/system/rlark-control-plane-handover.service <<UNIT
[Unit]
Description=The last snapshot of this control plane, for the node $SUCCESSOR that takes over
After=rlark-station-gateway.service
[Service]
ExecStart=$B/station-bootstrap snapshot-serve $ADDRESS:6444 $SUCCESSOR $(cat "$S/snapshot-dir") $K/pki
Restart=always
RestartSec=2
[Install]
WantedBy=multi-user.target
UNIT
  systemctl daemon-reload
  # Restarted: one that runs already serves the node named before.
  { systemctl enable rlark-control-plane-handover && systemctl restart rlark-control-plane-handover; } >/dev/null 2>&1 ||
    fail "the snapshot is not served: journalctl -u rlark-control-plane-handover"
}
stop_serving_snapshot() {
  systemctl disable --now rlark-control-plane-handover >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/rlark-control-plane-handover.service
}

resume() {
  local held_name elsewhere
  # A handover that stopped halfway holds the static pods too.
  [ -e "$S/handed-over" ] || [ -n "$(ls -A "$S/held" 2>/dev/null)" ] || fail "this control plane was not handed over"
  held_name=$(cat "$S/name")
  elsewhere=$(named_elsewhere "$held_name" "$ADDRESS")
  [ -z "$elsewhere" ] || fail "the site network gives $held_name to another machine ($elsewhere): the nodes look for the" \
    "control plane there. Give the name back first (SiteNetwork, names)"
  stop_serving_snapshot
  mv "$S"/held/*.yaml $K/manifests/
  systemctl enable --now kubelet >/dev/null 2>&1
  systemctl enable --now rlark-etcd-snapshot.timer >/dev/null 2>&1
  rm -f "$S/handed-over"
  retry 150 2 "the API does not answer after 5 min: journalctl -u kubelet" adm get --raw /readyz
  stamp "the control plane is running again, as it was when it was handed over"
  echo "Done."
}

# undo: the control plane is taken away; the machine goes back into the cluster it
# had left, if there is one.
undo() {
  local socket keep made_node old_node cordoned
  if [ ! -e "$S/leaving" ] && [ ! -e "$S/left" ] && [ ! -e "$S/init-started" ]; then
    stamp "no control plane was made on this machine by this installer: nothing to undo"
    exit 0
  fi
  socket=$(cat "$S/socket")
  keep=/var/backups/rlark-control-plane/removed-$(date +%Y%m%d%H%M%S)
  if initialized; then
    made_node=$(sed -n 's/.* node=//p' "$S/cluster")
    refuse_while_nodes_need_it "$(cat "$S/name")" "$made_node"
  fi
  install -d -m 700 "$keep"
  if initialized; then keep_what_is_removed "$keep" "$made_node"; fi
  stop_serving_snapshot
  systemctl disable --now rlark-etcd-snapshot.timer >/dev/null 2>&1 || true
  rm -f /etc/systemd/system/rlark-etcd-snapshot.timer /etc/systemd/system/rlark-etcd-snapshot.service /opt/rlark/bin/rlark-etcd-snapshot
  kube_reset "$B/bin/kubeadm" "$socket" "$keep/reset.log"
  rm -f $K/kubelet.conf.d/20-rlark-control-plane.conf
  hosts_name "" ""
  stamp "the control plane is removed"
  if [ -d "$OLD" ]; then
    restore_old_cluster "$OLD"
    old_node=$(node_name)
    cordoned="the old kubelet is started with its old identity, but its cluster did not let it uncordon $old_node in 2 min:"
    retry 60 2 "$cordoned kubectl uncordon $old_node there" old uncordon "$old_node"
    stamp "back in the cluster this machine had left, as $old_node, schedulable"
  else
    systemctl disable kubelet >/dev/null 2>&1 || true
    systemctl daemon-reload
  fi
  # The snapshot taken from another control plane goes too: the next takeover waits for one of its own.
  rm -rf "$S" "$HANDOVER"
  echo "Done."
}
# refuse_while_nodes_need_it NAME NODE: the control plane NAME on NODE is not taken from other nodes. They have
# theirs elsewhere when this one was handed over, or when the site network gives the name to another machine.
refuse_while_nodes_need_it() {
  if [ -e "$S/handed-over" ] || [ -n "$(named_elsewhere "$1" "$ADDRESS")" ]; then return 0; fi
  adm get --raw /readyz >/dev/null 2>&1 ||
    fail "the API of this control plane does not answer, so it cannot be seen whether other nodes are in its cluster:" \
      "start it first (systemctl start kubelet)"
  local others; others=$(adm get nodes -o name | grep -v "^node/$2\$" | tr '\n' ' ')
  [ -z "$others" ] || fail "other nodes are in this cluster ($others): they would be left without a control plane." \
    "Move them to another cluster first"
}
# keep_what_is_removed DIRECTORY NODE: /etc/kubernetes and, unless the last snapshot is made
# already, etcd's data.
keep_what_is_removed() {
  if [ ! -e "$S/handed-over" ]; then
    # etcd writes the snapshot where its pod has a directory of the machine.
    logged "$1/etcd-snapshot.log" "etcd snapshot" etcdctl "$2" snapshot save /var/lib/etcd/rlark-snapshot-kept.db
    mv /var/lib/etcd/rlark-snapshot-kept.db "$1/etcd-snapshot.db"
  fi
  (umask 077 && tar -cpf "$1/etc-kubernetes.tar" -C / etc/kubernetes)
  if [ -e "$S/handed-over" ]; then
    # A machine that was the cluster's control plane has no place to go back to.
    rm -rf "$OLD"
    stamp "kept in $1: /etc/kubernetes; the last snapshot is in $(cat "$S/snapshot-dir")"
  else
    stamp "kept in $1: /etc/kubernetes and a last snapshot of etcd"
  fi
}

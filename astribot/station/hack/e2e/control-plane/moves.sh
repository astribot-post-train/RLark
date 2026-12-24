# The robot cluster's control plane moves between machines, and what the robots see of it. Sourced by control-plane.sh.

# robot_identity NODE: what a robot is in its cluster by; robot_state: that, and the containers it runs.
robot_identity() { on "$1" sha256sum /etc/kubernetes/kubelet.conf /var/lib/kubelet/pki/kubelet-client-current.pem; }
robot_state() { robot_identity "$1"; on "$1" sh -c 'crictl ps -q 2>/dev/null | sort | sha256sum'; }

# server: the control plane moves from the workstation to another machine,
# from the workstation's last snapshot. The workstation is switched off; the
# site network gives the name the server's tunnel address (SiteNetwork,
# names), which is all the robots are told: their kubeconfigs and
# certificates stay as they are.
server() {
  local t0
  exists robot1 || robots ws
  on ws systemctl start rlark-etcd-snapshot
  k ws get nodes -o wide
  robot_identity robot1 > "$D/robot1-before"
  t0=$(now)
  docker rm -f -v "$P-ws" >/dev/null
  stamp "ws is switched off and gone"
  machine server
  echo server > "$D/robot-cp"
  first_tunnel server
  run_cp server CONTROL_PLANE_NAME=$ROBOT "${ROBOT_SUBNETS[@]}" \
    FROM_SNAPSHOT=/mnt/site/etcd-robot ETCD_SNAPSHOT_DIR=/mnt/site/etcd-robot-server
  stamp "the control plane is on server $(since "$t0") after ws was switched off"
  k server wait --for=condition=Ready node/server node/robot1 node/robot2 --timeout=300s
  stamp "the robots are Ready under it $(since "$t0") after ws was switched off"
  robot_identity robot1 | diff - "$D/robot1-before" && echo "robot1: its kubeconfig and its certificate are the ones it had"
  on robot1 getent hosts $ROBOT
  k server get nodes -o wide
  k server get pods -A -o wide
}

# The cluster as the nodes and its objects show it: who they are, not how they do.
cluster_state() {
  k "$1" get namespaces,nodes,deployments,daemonsets,secrets,configmaps,serviceaccounts -A \
    -o jsonpath='{range .items[*]}{.kind} {.metadata.namespace}/{.metadata.name} {.metadata.uid}{"\n"}{end}' | sort
}
# api_watch NODE: the API as a node's host sees it at the name, twice a second, until $D/api-watch.stop.
api_watch() {
  rm -f "$D/api-watch.stop"
  while [[ ! -e $D/api-watch.stop ]]; do
    echo "$(now) $(on "$1" curl -sk -m 1 -o /dev/null -w '%{http_code}' "https://$ROBOT:6443/readyz" 2>/dev/null || true)"
    sleep 0.4
  done > "$D/api-watch.log"
}
api_outage() {
  touch "$D/api-watch.stop"; wait
  awk '
    $2 != 200 && $2 != 401 && $2 != 403 {if (!first) first = $1; last = $1; lost++}
    END {
      printf "the API at the name, seen from a robot: %d probes without an answer, ", lost
      printf "from the first to the last of them %.1f s\n", last - first
    }
  ' "$D/api-watch.log"
}
# changed_objects NODE: the objects of the cluster of NODE that are not the ones they were ($D/state-before).
changed_objects() {
  cluster_state "$1" > "$D/state-after"
  diff "$D/state-before" "$D/state-after" | grep '^[<>]' || echo "  none"
}
# restart_machine NODE: a machine that handed its control plane over restarts; what of it comes back.
restart_machine() {
  docker restart "$P-$1" >/dev/null
  sleep 25
  tunnels
  on "$1" sh -c '
    listeners() { ss -Hltn "sport = :$1" | wc -l; }
    echo "after the restart of the machine: kubelet $(systemctl is-active kubelet)," \
      "API port $(listeners 6443) listeners, etcd port $(listeners 2379)," \
      "snapshot service $(systemctl is-active rlark-control-plane-handover)"'
}
# takeover_to A B: A hands its control plane over; B, a worker of the cluster,
# takes it from A's last snapshot; the site network gives the name to B. The
# snapshot directory is on storage both have (a person carries it, on a site).
takeover_to() {
  local from=$1 to=$2 t0 status
  exists robot1 || robots "$from"
  join_worker "$to" "$from"
  cluster_state "$from" > "$D/state-before"
  for robot in robot1 robot2; do robot_state $robot > "$D/$robot-before"; done
  api_watch robot2 &
  t0=$(now)
  # B is started first and waits for A's snapshot.
  run_cp "$to" CONTROL_PLANE_NAME=$ROBOT "${ROBOT_SUBNETS[@]}" FROM_CONTROL_PLANE=${TUN[$from]} \
    ETCD_SNAPSHOT_DIR=/mnt/site/etcd-robot-$to > "$D/takeover-$to.log" 2>&1 &
  local taking=$!
  run_cp "$from" handover SUCCESSOR=$to
  stamp "handed over $(since "$t0") after the command"
  if [[ -n ${REBOOT_A:-} ]]; then restart_machine "$from"; fi
  # A robot, a node of the cluster too, is not given the cluster's keys.
  status=$(on robot1 curl -s -m 5 -o /dev/null -w '%{http_code}' --cacert /etc/kubernetes/pki/ca.crt \
    --cert /var/lib/kubelet/pki/kubelet-client-current.pem --resolve "$ROBOT:6444:${TUN[$from]}" "https://$ROBOT:6444/" || true)
  echo "robot1 asks for the snapshot with its kubelet's certificate: HTTP $status"
  until grep -q 'left the old cluster\|no longer a worker' "$D/takeover-$to.log"; do sleep 0.5; done
  stamp "$to has the snapshot $(since "$t0") after the handover began; the name is given to it now"
  name_robot_cp "$to"
  wait $taking
  sed 's/^/    /' "$D/takeover-$to.log"
  k "$to" wait --for=condition=Ready "node/$to" node/robot1 node/robot2 --timeout=300s
  stamp "the robots are Ready under $to $(since "$t0") after the handover began"
  echo "objects that are not the ones they were (none but the two control planes' own are expected):"
  changed_objects "$to"
  for robot in robot1 robot2; do
    robot_state $robot | diff - "$D/$robot-before" >/dev/null &&
      echo "$robot: its kubeconfig, its certificate and its containers are the ones it had"
  done
}
takeover() {
  local from=${1:-ws} to=${2:-server}
  takeover_to "$from" "$to"
  sleep 60; api_outage
  run_cp "$from" undo
  k "$to" get nodes -o wide
}
# takeover_back: the same, and then back: the name is given back, A takes up
# where it stopped, B gives the control plane up and is the worker it was.
takeover_back() {
  local from=${1:-ws} to=${2:-server} t0
  takeover_to "$from" "$to"
  t0=$(now)
  name_robot_cp "$from"
  run_cp "$from" resume
  run_cp "$to" undo
  k "$from" wait --for=condition=Ready "node/$from" "node/$to" node/robot1 node/robot2 --timeout=300s
  stamp "back under $from, $to a worker again, $(since "$t0") after the name was given back"
  sleep 30; api_outage
  echo "objects that are not the ones they were before the handover:"
  changed_objects "$from"
  k "$from" get nodes -o wide
}
# move_cp TO: hack/move-control-plane.sh as an administrator runs it from a
# machine of the site (robot2 here: it resolves the control plane's name by
# the site's names, wherever that is). The harness has no management plane:
# the tool's kubectl is a stand-in (stand-ins/kubectl).
move_cp() {
  local to=$1 from; from=$(cat "$D/robot-cp" 2>/dev/null || echo ws)
  join_worker "$to" "$from"
  for node in "$from" "$to"; do
    on "$node" sh -c "ctr -a /run/containerd-fleet/containerd.sock -n k8s.io images import - ||
      ctr -n k8s.io images import -" < "$D/installer.tar" >/dev/null 2>&1
  done
  on "$from" cat /etc/kubernetes/admin.conf | on robot2 sh -c 'cat > /root/admin.conf'
  cluster_state "$from" > "$D/state-before"
  api_watch robot1 &
  HARNESS=$HERE/control-plane.sh SITE_NAMES="$ROBOT $OFFICE" ADMIN_MACHINE=$P-robot2 PATH=$HERE/control-plane/stand-ins:$PATH KCP=none \
    "$REPO/astribot/station/hack/move-control-plane.sh" none "$to" "$INSTALLER"
  sleep 60; api_outage
  echo "objects that are not the ones they were (none but the two control planes' own are expected):"
  changed_objects "$to"
  on "$to" tail -5 /var/lib/rlark/bootstrap/control-plane.log
}

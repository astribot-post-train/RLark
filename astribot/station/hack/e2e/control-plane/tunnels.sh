# What station-controller and the agents do for the machines' tunnels. Sourced by control-plane.sh.

# document NODE: the machine's tunnel as station-controller would compute it
# from the keys that are known: every other machine is a peer at its address.
# The names the site network declares (SiteNetwork, names) are in every
# machine's document, and its tunnel service keeps them in /etc/hosts; with
# NO_NAMES, a site network that declares no names and no name servers yet.
# SITE_DNS is the name server it declares.
document() {
  local node=$1 peer robot_cp names=()
  robot_cp=$(cat "$D/robot-cp" 2>/dev/null || echo ws)
  [[ -n ${NO_NAMES:-} ]] ||
    names=(--dns "${SITE_DNS:-172.18.0.1}" --name "$ROBOT=${TUN[$robot_cp]}" --name "$OFFICE=${TUN[office]}")
  for peer in "${!IP[@]}"; do
    [[ $peer != "$node" && -e $D/keys/$peer ]] || continue
    echo "$(cat "$D/keys/$peer") ${IP[$peer]} ${TUN[$peer]}"
  done | python3 "$HERE/control-plane/tunnel_document.py" "${TUN[$node]}" "${names[@]}"
}
# tunnels: every machine gets its document the way its agent would store it:
# beside a host service, or for the pod that runs the tunnel of an office node.
tunnels() {
  local node
  for node in "${!IP[@]}"; do
    exists "$node" && [[ -e $D/keys/$node ]] || continue
    document "$node" > "$D/tunnel-$node.json"
    on "$node" sh -c 'if [ -d /run/station-network ]; then cat > /run/station-network/config.json; fi' < "$D/tunnel-$node.json"
  done
  if exists office && [[ -e $D/tunnel-ws.json ]] && k office get namespace station-system >/dev/null 2>&1; then
    k office -n station-system create configmap tunnel-documents --from-literal=ws.json="$(cat "$D/tunnel-ws.json")" \
      --dry-run=client -o yaml |
      k office apply -f - >/dev/null
  fi
}
# name_robot_cp NODE: the site network gives the robot cluster's name to NODE (SiteNetwork, names).
name_robot_cp() { echo "$1" > "$D/robot-cp"; tunnels; }
# name_moved_to ADDRESS: the same by the tunnel address, as the SiteNetwork is told it (stand-ins/kubectl).
name_moved_to() {
  local node
  for node in "${!TUN[@]}"; do
    if [[ ${TUN[$node]} == "$1" ]]; then name_robot_cp "$node"; fi
  done
}
# first_tunnel NODE: what an administrator gives a machine that is to become a
# control plane and is in no cluster: its key is made and declared, and the
# machine gets a document of its own (a site has no tool for this: there, a
# machine gets its tunnel by joining a cluster as a node, admit-node.sh).
first_tunnel() {
  local node=$1
  on "$node" sh -c 'mkdir -p /opt/rlark/bin /etc/rlark/station && cd /opt/rlark/bin &&
    cat > station-gateway && chmod 755 station-gateway' < "$D/bin/station-gateway"
  on "$node" /opt/rlark/bin/station-gateway --public-key > "$D/keys/$node"
  tunnels
  on "$node" sh -c 'cat > /etc/rlark/station/bootstrap.json' < "$D/tunnel-$node.json"
}

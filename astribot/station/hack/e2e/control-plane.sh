#!/bin/bash
# Isolated run of "this machine becomes the control plane of a cluster"
# (bootstrap/control-plane.sh) in the shape of the site's use of it: a
# workstation that is a worker of the office cluster becomes the control plane
# of a robot cluster, whose robots join it with the installer; later the
# control plane moves on to a server, from a snapshot.
#
# The machines are containers with systemd and a containerd (a node image
# with Kubernetes taken out), never more than three at a time:
#   office   control plane of the office cluster (made by the mode itself)
#   ws       the workstation: a worker of the office cluster whose tunnel a pod
#            runs, with a process and a container outside Kubernetes that must
#            never restart, and a kubelet setting of its own
#   robot1   a robot's computer, a worker of the robot cluster
#   robot2   likewise
#   server   the machine the control plane moves to at the end
# There is no management plane here. hack/e2e/stationstub answers the
# installer's redeem call, and this script does what station-controller and
# the agents do for the tunnel: it writes each machine's WireGuard document
# from the keys it has seen. The tunnels are real WireGuard interfaces in the
# machines' network namespaces. migrate-node.sh needs the management plane and
# is not run: its Job is (move), with install.sh's migrate path on the node.
#
#   control-plane.sh bundle             the installer of VERSION with the control plane's images and Calico
#   control-plane.sh up                 stub, office (control plane), ws (its worker, tunnel by a pod, see workstation)
#   control-plane.sh robot_cp ws        run the mode on ws for the robot cluster ("robot_cp ws undo" takes it back)
#   control-plane.sh robots [CP]        robot1 + robot2 join the robot cluster whose control plane is CP (ws)
#   control-plane.sh move NODE          a robot from the cluster of ws to the office one (BREAK=yes: a join that fails)
#   control-plane.sh server             the control plane from ws to a new machine, from a snapshot
#   control-plane.sh takeover [A [B]]   the control plane moves with its cluster from A to B, a worker of it, while
#                                       both run (handover, FROM_SNAPSHOT, undo); "takeover_back" stops halfway and goes back
#   control-plane.sh refusals NODE      what the mode refuses before it changes anything
#   control-plane.sh addresses NODE     where an address of the machine's own network is held: nowhere
#   control-plane.sh relocate           ws is carried to another network and boots there
#   control-plane.sh reboot NODE        a machine restarts; its calico-node comes back by itself
#   control-plane.sh vip NODE...        the API's Service address from a robot's host network
#   control-plane.sh down
# KUBE_DIR holds <version>/{kubeadm,kubelet,kubectl}, CONTAINERD_BIN the static containerd,
# containerd-shim-runc-v2, ctr and runc (bootstrap/build.sh), CALICO is the project's manifest.
# Functions are run by name: the machines, tunnels and images they stand on and
# the scenarios themselves are in control-plane/*.sh.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$HERE/../../../.." && pwd)
P=${CPR_PREFIX:-cpr}
D=${CPR_DIR:-$REPO/../cp-rehearsal/run}
VERSION=${VERSION:-v1.36.6}
KUBE_DIR=${KUBE_DIR:-$REPO/../kube}
CONTAINERD_BIN=${CONTAINERD_BIN:-$REPO/../containerd}
CALICO=${CALICO:-$REPO/../calico/v3.32.3/calico.yaml}
CALICO_VERSION=v3.32.3
NODE_IMAGE=${NODE_IMAGE:-kindest/node:v1.35.0}
INSTALLER=rlark/node-bootstrap:${TAG:-$P-$VERSION}
GATEWAY_IMAGE=station-v2/station-wireguard:$P
ROBOT=cp.cpr-robot.rlark.internal OFFICE=cp.cpr-office.rlark.internal
ROBOT_SUBNETS=(POD_SUBNET=10.242.0.0/16 SERVICE_SUBNET=10.243.0.0/16)
# The machines' addresses in the network they stand in: 172.18.0.<BASE + n>.
# ws-moved is the workstation's after it was carried to another network.
B=${CPR_BASE:-200}
declare -A IP=(
  [office]=172.18.0.$((B+1)) [ws]=172.18.0.$((B+5)) [ws-moved]=172.18.0.$((B+15))
  [robot1]=172.18.0.$((B+3)) [robot2]=172.18.0.$((B+4)) [server]=172.18.0.$((B+9)))
# A robot's own network: every robot's computer has this address in it.
ROBOT_INNER=192.168.0.10
if [[ -e $D/ip-ws ]]; then IP[ws]=$(cat "$D/ip-ws"); fi
declare -A TUN=([office]=10.254.240.1 [ws]=10.254.240.5 [robot1]=10.254.240.3 [robot2]=10.254.240.4 [server]=10.254.240.9)
. "$HERE/../lib.sh"
. "$HERE/lib.sh"
now() { date +%s.%N; }
since() { printf '%.1f s' "$(echo "$(now) - $1" | bc)"; }
on() { local node=$1; shift; docker exec -i "$P-$node" "$@"; }
# k NODE ...: kubectl as the administrator of the cluster whose control plane NODE is.
k() { local node=$1; shift; on "$node" env PATH=/opt/rlark/bin:/usr/bin:/bin kubectl --kubeconfig /etc/kubernetes/admin.conf "$@"; }
exists() { docker inspect "$P-$1" >/dev/null 2>&1; }

for part in images tunnels machines scenarios moves; do . "$HERE/control-plane/$part.sh"; done

down() {
  local name
  for name in $(docker ps -a --format '{{.Names}}' | grep "^$P-"); do docker rm -f -v "$name" >/dev/null; done
  # The machines wrote into the shared directory as root.
  if [[ -d $D/storage ]]; then docker run --rm -v "$D:/d" busybox:1.36 rm -rf /d/storage /d/stub; fi
  rm -rf "$D/keys" "$D/pki" "$D"/hosts-* "$D"/tunnel-*.json "$D/admit.log" "$D/programs"
}

"$@"

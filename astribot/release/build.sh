#!/bin/bash
# Builds a release, or the installer's base, on the management machine from this clone of RLark:
#   astribot/release/build.sh RLARK_COMMIT FLEET_COMMIT   the release ci-<r7>-<f7>; its file comes back into astribot/release/releases/
#   astribot/release/build.sh base RLARK_COMMIT            the installer's base of the commit's Dockerfile.base
# The commit's tree goes to the machine ENTRY (its ssh destination, whose user runs sudo), whose run.sh builds it, one
# build at a time; run.sh says what the BUILD_… and VITE_… variables do that are set here. FLEET_COMMIT is Fleet's
# commit in full, whose images Fleet's build Jobs made; a release of RLark alone names the live release's (its
# source.fleet). A build takes long: run it where the ssh session is not lost (tmux).
set -euo pipefail
entry=${ENTRY:-5090}
cd "$(dirname "$0")/../.."

# The console's camera options: the nodes WHEP is for are named with it, as the console would take none for all.
VITE_STATION_WHEP=${VITE_STATION_WHEP:-0} VITE_STATION_WHEP_NODES=${VITE_STATION_WHEP_NODES:-}
if [[ $VITE_STATION_WHEP == 1 && -z $VITE_STATION_WHEP_NODES ]]; then
  echo "VITE_STATION_WHEP=1 requires comma-separated Kubernetes node names in VITE_STATION_WHEP_NODES" >&2
  exit 1
fi

if [[ $1 == base ]]; then
  what=base
  rlark=$(git rev-parse --verify "${2:?the RLark commit}^{commit}")
  name=base-${rlark:0:7}
else
  rlark=$(git rev-parse --verify "$1^{commit}") fleet=${2:?the Fleet commit, in full}
  [[ $fleet =~ ^[0-9a-f]{40}$ ]] || { echo "Fleet's commit is named in full (40 hex digits), not $fleet" >&2; exit 1; }
  what=release name=ci-${rlark:0:7}-${fleet:0:7}
fi
work=/var/lib/rlark/release/builds/$name
mapfile -t limits < <(env | grep -E '^BUILD_(MEMORY|RESERVE|CPUS|PARALLELISM|WAIT)=[0-9]+$')
camera=("VITE_STATION_WHEP=$VITE_STATION_WHEP" "VITE_STATION_WHEP_NODES=$VITE_STATION_WHEP_NODES")
# receive.sh runs there from its text, with run.sh's arguments and environment. ssh joins its words into one line for
# the login shell there: each is quoted (@Q), so it arrives as it is here.
receive=$(<astribot/release/receive.sh)
command=(sudo env "${limits[@]}" "${camera[@]}" bash -c "$receive" receive.sh "$what" "$work" "$rlark" ${fleet:+"$fleet"})
git archive "$rlark" | ssh -o ServerAliveInterval=30 "$entry" "${command[@]@Q}"
[[ $1 == base ]] && exit 0
ssh "$entry" sudo cat "$work/rlark/astribot/release/releases/$name.yaml" > "astribot/release/releases/$name.yaml"
echo "astribot/release/releases/$name.yaml: commit it once it is live, with environments/live.yaml's release: naming it"

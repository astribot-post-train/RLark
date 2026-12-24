# The management machine's side of build.sh, which sends this text as root's command there: takes the tree's git archive
# on standard input, unpacks it into WORK and runs its run.sh.
#   BUILDS WORK [VARIABLE=VALUE ...] run.sh [ARGUMENT ...]
# The lock is taken before WORK is laid down and held until run.sh ends (exec keeps its descriptor).
set -eu
builds=$1 work=$2
shift 2
mkdir -p "$builds"
exec 9> "$builds/lock"
flock -n 9 || { echo "another build holds $builds/lock" >&2; exit 1; }
rm -rf "$work"
mkdir -p "$work/rlark"
cat > "$work/rlark.tar"
tar -C "$work/rlark" -xf "$work/rlark.tar"
exec env "$@"

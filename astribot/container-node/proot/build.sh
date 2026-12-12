#!/usr/bin/env bash
# The proot rlark-container-node runs containers with: upstream proot v5.5.0 and our patch (proot.patch), built on the
# machine that runs it (it links libtalloc2), into <output>. Needs git, gcc, make and libtalloc-dev. A machine that
# cannot reach GitHub passes a clone or git bundle of upstream proot as <source>.
#   build.sh <output> [<source>]
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd) out=$1 work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
git clone -q "${2:-https://github.com/proot-me/proot}" "$work/proot"
git -C "$work/proot" checkout -q 25dc6a3134891f98a79f57ce1c2c1b23ff15cad1  # v5.5.0
git -C "$work/proot" apply "$here/proot.patch"
make -s -C "$work/proot/src" loader.elf proot
install -m 755 "$work/proot/src/proot" "$out"

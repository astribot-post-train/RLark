#!/usr/bin/env bash
set -euo pipefail

source_dir=$(cd -- "$(dirname -- "$0")" && pwd)
runtime_dir="${RL_SECRETARY_RUNTIME:-$HOME/.local/lib/rl-secretary-v21}"
stage_dir=$(mktemp -d)
trap 'rm -rf -- "$stage_dir"' EXIT

cp -- "$runtime_dir"/*.py "$stage_dir/"
if ! (cd "$stage_dir" && git apply --check "$source_dir/runtime.patch" 2>/dev/null); then
    (cd "$stage_dir" && git apply --reverse --check "$source_dir/runtime.patch")
else
    (cd "$stage_dir" && git apply "$source_dir/runtime.patch")
fi
cp -- "$source_dir"/{briefing,verification,replay}.py "$stage_dir/"
python3 -B "$stage_dir/replay.py" >&2
if [[ ${1:-} == --preview ]]; then
    python3 -IB "$stage_dir/briefing.py" "${2:-morning}"
fi

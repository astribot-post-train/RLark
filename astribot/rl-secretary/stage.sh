#!/usr/bin/env bash
set -euo pipefail

source_dir=$(cd -- "$(dirname -- "$0")" && pwd)
runtime_dir="${RL_SECRETARY_RUNTIME:-$HOME/.local/lib/rl-secretary-v21}"
stage_dir=$(mktemp -d)
trap 'rm -rf -- "$stage_dir"' EXIT

if [[ ${1:-} == --jsonl && $# == 2 && ( $2 == baseline || $2 == candidate ) ]]; then
    files=(activities activity22 card_copy notify project_board release_card release_prompt watch)
    for file in "${files[@]}"; do
        cp -- "$runtime_dir/$file.py" "$stage_dir/"
    done
    if [[ $2 == baseline ]]; then
        for file in briefing verification; do
            git -C "$source_dir" show "04d055f326601b269858ef455e8918716844d91c:astribot/rl-secretary/$file.py" > "$stage_dir/$file.py"
        done
    else
        cp -- "$source_dir"/{briefing,verification,shadow}.py "$stage_dir/"
    fi
    cp -- "$source_dir/replay-jsonl.py" "$stage_dir/"
    bwrap --unshare-all --die-with-parent --clearenv --setenv HOME /tmp \
        --ro-bind /usr /usr --ro-bind /lib /lib --ro-bind-try /lib64 /lib64 \
        --ro-bind-try /etc/ld.so.cache /etc/ld.so.cache --dev /dev --tmpfs /tmp \
        --ro-bind "$stage_dir" /replay --chdir /replay \
        /usr/bin/python3 -IB /replay/replay-jsonl.py "$2"
    exit
fi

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

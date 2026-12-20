#!/usr/bin/env bash
set -euo pipefail
umask 077

source_dir=$(cd -- "$(dirname -- "$0")" && pwd)
runtime_dir="$HOME/.local/lib/rl-secretary-v21"
unit_dir="$HOME/.config/systemd/user"
state_dir="$HOME/.local/state/rl-secretary-v21"
openclaw="$HOME/openclaw-trial/openclaw-trial"
old_job=60d0fe25-0294-4877-969b-8e8a5589422e
files=(activities.py astra_scan.py notify.py project_board.py)
timers=(rl-secretary-morning.timer rl-secretary-evening.timer)
units=("${timers[@]}" rl-secretary-briefing@.service)

if [[ ${1:-} == --rollback && $# == 2 ]]; then
    backup=$2
    for file in "${files[@]}"; do
        test -f "$backup/$file"
    done
    systemctl --user disable --now "${timers[@]}"
    systemctl --user stop rl-secretary-briefing@morning.service rl-secretary-briefing@evening.service
    (
        flock -x 9
        for file in "${files[@]}"; do
            install -m 600 "$backup/$file" "$runtime_dir/$file.rl506"
            mv -fT "$runtime_dir/$file.rl506" "$runtime_dir/$file"
        done
    ) 9>"$state_dir/board.lock"
    for unit in "${units[@]}"; do
        unlink "$unit_dir/$unit"
    done
    systemctl --user daemon-reload
    "$openclaw" cron enable "$old_job" >/dev/null
    exit
fi
if (( $# )); then
    echo 'Usage: rollout.sh [--rollback BACKUP_DIR]' >&2
    exit 2
fi

bash "$source_dir/stage.sh"
for unit in "${units[@]}"; do
    if [[ -e "$unit_dir/$unit" ]]; then
        echo "Unit already exists: $unit" >&2
        exit 1
    fi
done
for file in briefing.py verification.py; do
    if [[ -e "$runtime_dir/$file" ]] && ! cmp -s "$runtime_dir/$file" "$source_dir/$file"; then
        echo "Runtime file already exists: $file" >&2
        exit 1
    fi
done
# The old job must be active and must target the same group as the existing notifier.
"$openclaw" cron list --all --json | python3 -c '
import ast, json, sys
from pathlib import Path
module = ast.parse(Path(sys.argv[1]).read_text())
group = next(ast.literal_eval(node.value) for node in module.body if isinstance(node, ast.Assign)
             and any(isinstance(t, ast.Name) and t.id == "GROUP" for t in node.targets))
job = next(j for j in json.load(sys.stdin)["jobs"] if j["id"] == sys.argv[2])
delivery = job["delivery"]
assert job["enabled"] and job["name"] == "工作日早报", "unexpected morning job"
assert delivery["channel"] == "feishu" and delivery["to"].removeprefix("chat:") == group, "route mismatch"
' "$runtime_dir/notify.py" "$old_job"

backup=$(mktemp -d "$state_dir/item506-before.XXXXXXXX")
echo "Rollback backup: $backup"
(
    flock -x 9
    cp -p -- "${files[@]/#/$runtime_dir/}" "$backup/"
    cd "$runtime_dir"
    git apply --check "$source_dir/runtime.patch"
    install -m 600 "$source_dir/verification.py" "$source_dir/briefing.py" "$runtime_dir/"
    git apply "$source_dir/runtime.patch"
) 9>"$state_dir/board.lock"
install -m 644 "${units[@]/#/$source_dir/units/}" "$unit_dir/"
systemctl --user daemon-reload
"$openclaw" cron disable "$old_job" >/dev/null
if ! systemctl --user enable --now "${timers[@]}"; then
    systemctl --user disable --now "${timers[@]}"
    "$openclaw" cron enable "$old_job" >/dev/null
    exit 1
fi
systemctl --user list-timers --all "${timers[@]}"

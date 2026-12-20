# RL Secretary project cards and briefings

The local RL Secretary uses the existing development-progress shared group. Project cards put up to three evidence-backed items first, with the owner or “unknown,” the next action, and the public source. Recorded progress appears separately. Release details, topic notes, history, and links remain available. Existing model-assisted commentary appears under a collapsed section marked for review.

The weekday timers run at 09:30 and 18:30 Asia/Shanghai. Morning covers carryovers, priorities, and progress since the previous weekday evening. Evening covers recorded work, verified closures, and open blockers. The same unchanged carryovers and empty windows are logged locally without posting. Newly detected feed failures or uncertain deliveries appear in the next eligible summary. When the feed is unavailable the briefing uses the last saved evidence. The rules run independently of the model.

## Public verification records

Use the existing structured public devlog feed. The first pass reads the previous seven days and subsequent passes read new sequence numbers. Open cases persist across days and restarts in `~/.local/state/rl-secretary-v21/notifications.sqlite`. The weekday slots recheck open cases and advance the next check time even when the group has already received the same evidence.

A case uses the repository, component, and exact feature or problem name. To close it, file a later public development note under the same repository and component with the exact case name as `功能名称`. Set `本次完成` to `已验证：<exact recorded next action>` and `当前阶段` to the corresponding pass result. Real-device and on-site checks require `真机验证通过` or `现场验证通过`. For attention notes, use a stable `问题名称` so the later development note can match it. Use a specific verification action short enough to fit the public field limit. Repeated open notes are deduplicated. A new dated note after closure can reopen the case.

## Local rollout and acceptance

Run these commands in the Astribot worktree on the existing secretary host as the account that owns the user units.

```bash
devlog release guide
devlog show -n 20
bash astribot/rl-secretary/stage.sh
bash astribot/rl-secretary/stage.sh --preview morning
bash astribot/rl-secretary/stage.sh --preview evening
bash astribot/rl-secretary/rollout.sh
systemctl --user list-timers --all 'rl-secretary-morning.timer' 'rl-secretary-evening.timer'
```

The rollout patches `~/.local/lib/rl-secretary-v21`, adds timer units under `~/.config/systemd/user`, and disables the existing OpenClaw morning job after checking that its Feishu destination matches the notifier. The disabled job retains its history. The new jobs call the existing authenticated notifier and accept no destination override. For previews, omit `--send`. Previews read live public notes into a temporary database and print a card without publishing it.

Inspect scheduled runs with `journalctl --user -u rl-secretary-briefing@morning.service -u rl-secretary-briefing@evening.service`. A slot with an uncertain delivery receipt requires checking the real group history before retrying. A feed gap calls for recovery of the missing public notes from 5090 before advancing the cursor.

To roll back, use the backup path printed by the rollout.

```bash
bash astribot/rl-secretary/rollout.sh --rollback /path/from/rollout
```

This stops the two timers, restores the previous runtime files, and re-enables the same OpenClaw job. Keep the SQLite history for inspection and recovery. If a morning bulletin already went out, restore the old schedule after that morning's slot has passed.

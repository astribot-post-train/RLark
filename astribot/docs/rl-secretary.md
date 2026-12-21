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

## Offline replay of #506 and the #508 shadow candidate

Run from the repository root on Linux with Python 3.10+, Git, Bubblewrap and user namespaces. Supply the eight Python modules listed by the JSONL branch of [stage.sh](../rl-secretary/stage.sh) from a #506-installed runtime. Set `RL_SECRETARY_RUNTIME` to a frozen copy to reproduce a run. The default is the local installed-runtime path. Baseline mode takes `briefing.py` and `verification.py` directly from commit `04d055f326601b269858ef455e8918716844d91c`. Candidate mode adds the shadow rules. Both use the same remaining modules.

```bash
bash astribot/rl-secretary/stage.sh --jsonl baseline < scenario.jsonl > baseline.jsonl
bash astribot/rl-secretary/stage.sh --jsonl candidate < scenario.jsonl > candidate.jsonl
python3 -B astribot/rl-secretary/test-replay-jsonl.py
```

Supply exactly four string fields per line, `id`, `at`, `source` and `text`. Use chronological order. `D1 09:00` means Monday, December 21, 2026 at 09:00 in Beijing, and later day numbers advance one calendar day at a time. Full timestamps in `YYYY-MM-DD HH:MM` also work. Each run starts empty. An identical repeat of a source and ID is deduplicated, and conflicting reuse is reported separately.

- `G1` and `G2` are independent group transcripts. `fact/*` is caller-supplied evidence. Use `fact/health`, `fact/device`, `fact/git` and `fact/ci` for recognizable source types. These labels do not authenticate a claim.
- `devlog` accepts the structured public note object encoded in `text`, with the replay clock supplying `stamp`. `devlog/card` accepts the native release-card text inside an explicitly synthetic trusted envelope. `clock/morning` and `clock/evening` exercise the briefing slots.
- Each row reports the decision, a proposed message or null, evidence, capability gap, disposition and actual execution. Quiet decisions have no proposed outbound message. The candidate isolates group histories even where an explicit affected pool or robot lets it correlate a case internally. Repair proposals require fresh reproduction and unclaimed evidence in the current observation. A later observation can update the original proposal. Queued items require fresh evidence before admission, and shadow limits are five proposals per day and two concurrent.
- Networking, host credentials, group delivery, dispatch and production operations are outside the replay environment. The candidate runs deterministic rules over supplied text. It keeps Dashboard release stages separate from incident records, preserves same-source evidence references, and cancels collection reminders after explicit acceptance meets the recorded target. It marks interaction and external source checks as unverified. Its `@RL秘书` branch records the explicit entry point. It does not exercise the live responder.

#The shadow rules group current clauses by explicit pool or device. Quoted, historical, hypothetical and negated text does not by itself trigger an alert. Compare the stable internal incident key with the source-local case history. A recurrence after recovery can propose a new alert and expires the old owner commitment. Messages with multiple simultaneous failure targets are marked unresolved and require separately scoped evidence. These rules cover structured cues in text and can miss unrecognized expressions.

Homepage and export failures have separate incident records. Heartbeat observations preserve the action-safety state and do not increment confirmed-stop counts. The replay classifies integration, pull requests, release records, rollback intent or cancellation, and hotfix claims separately. If the text retains a recognizable danger cue but does not establish a current incident, the candidate records a silent read-only check. Supplied runtime and release summaries still require independent source verification.

## Baseline observed on December 21, 2026

The devlog deployment guide and recent devlog entries were read. The installed briefing and verification modules matched #506 byte for byte and the installed notifier, board and scan passed the reverse patch check. Systemd reported the OpenClaw gateway running and the enabled ten-minute Feishu collection, two-minute risk follow-up, five-minute code review and weekday 09:30/18:30 timers waiting. The three configured Feishu groups required mentions. The morning unit had run and the evening timer had no prior activation at the time of inspection. The separate read and inference sockets were listening. The existing follow-up implementation checks the risk receipt, group and owner before reconciling. No Feishu delivery, model result, read-tool execution, historic OpenClaw cron receipt or production reply was verified.

The frozen round-one input yielded 36 baseline rows without a structured release-card trigger. Of those rows, 26 were free-form group messages and 10 were independent facts. Separate local tests exercised real #506 public-note ingestion, project-card rendering, briefing decisions, duplicate suppression and closure/recovery. The test envelope and receipts exist only in memory.

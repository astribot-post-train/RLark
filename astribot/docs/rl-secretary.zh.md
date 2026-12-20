# RL 秘书项目卡与工作日简报

本机 RL 秘书沿用开发进度共享群。项目卡首屏优先展示最多三项有证据的风险或待核实事项，附负责人（无法确定时标注未知）、下一步和公开来源。已记录进展单独展示。发布说明、事项详情、历史和链接可继续查看。原有模型辅助判断放在标明「待复核」的折叠区。

工作日按北京时间 09:30、18:30 运行。早报汇总跨日待办、当天优先事项和上一工作日晚报以来的进展。晚报汇总当天已记录的完成项、已核实的结案和未关闭的阻塞。空窗口及已发过且无变化的待办只记本机日志。新发现的数据采集失败或投递回执不明会在下一次符合条件的简报中标明。数据源不可用时沿用已保存的证据。规则独立于模型运行。

## 公开核实记录

使用现有结构化公开 devlog。首次收录最近七天，后续按序号增量读取。未关闭事项存放在 `~/.local/state/rl-secretary-v21/notifications.sqlite`，支持跨日和重启。每个工作日时段都会复查并更新下次复查时间，即使群里已收到相同证据。

待核实例由仓库、组件和完整功能名称或问题名称确定。结案时在同一仓库和组件提交晚于原记录的公开「开发」，将 `功能名称` 填为原事项全名，`本次完成` 填为 `已验证：<原记录的下一步原文>`，并在 `当前阶段` 写对应的通过结果。真机或现场待核实事项要求填写 `真机验证通过` 或 `现场验证通过`。发布「注意」时建议填写固定的 `问题名称`，方便后续精确匹配。核实动作应具体并符合公开字段长度。待办期间的重复记录会去重，已结案事项收到日期更新的记录后可以重新打开。

## 本机部署与验收

在当前秘书宿主机以用户服务所属账号进入 Astribot 工作树执行。

```bash
devlog release guide
devlog show -n 20
bash astribot/rl-secretary/stage.sh
bash astribot/rl-secretary/stage.sh --preview morning
bash astribot/rl-secretary/stage.sh --preview evening
bash astribot/rl-secretary/rollout.sh
systemctl --user list-timers --all 'rl-secretary-morning.timer' 'rl-secretary-evening.timer'
```

部署会更新 `~/.local/lib/rl-secretary-v21`，并在 `~/.config/systemd/user` 安装定时器。核对旧 OpenClaw 早报的飞书目标和通知器一致后，将旧任务停用并保留历史。新任务沿用通知器的现有身份和目的地。预览省略 `--send`，从公开数据源读取并写入内存数据库，只输出卡片。

使用 `journalctl --user -u rl-secretary-briefing@morning.service -u rl-secretary-briefing@evening.service` 查看调度日志。若投递回执不明，先到共享群核对历史再决定是否重试。若发现数据源序号断档，需先从 5090 恢复缺失的公开记录再推进游标。

回滚时传入部署输出的备份路径。

```bash
bash astribot/rl-secretary/rollout.sh --rollback /path/from/rollout
```

回滚会停用两个定时器，恢复旧脚本，重新启用原 OpenClaw 任务。保留 SQLite 历史以便核查和恢复。若当天早报已发，等当天早报时段过去后再恢复旧调度。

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

## #506 基线和 #508 影子候选的离线回放

在 Linux 仓库根目录执行，需要 Python 3.10+、Git、Bubblewrap 和用户命名空间。从已安装 #506 的运行时提供 [stage.sh](../rl-secretary/stage.sh) 的 JSONL 分支所列的八个 Python 模块。用 `RL_SECRETARY_RUNTIME` 指向冻结副本即可复跑。默认使用本机已安装运行时目录。基线模式直接读取提交 `04d055f326601b269858ef455e8918716844d91c` 的 `briefing.py` 和 `verification.py`。候选模式增加影子规则，其余模块共用。

```bash
bash astribot/rl-secretary/stage.sh --jsonl baseline < scenario.jsonl > baseline.jsonl
bash astribot/rl-secretary/stage.sh --jsonl candidate < scenario.jsonl > candidate.jsonl
python3 -B astribot/rl-secretary/test-replay-jsonl.py
```

每行恰好四个字符串字段 `id`、`at`、`source`、`text`，按时间顺序输入。`D1 09:00` 表示北京时间 2026 年 12 月 21 日星期一 09:00，后续天数按日历日增加。也支持 `YYYY-MM-DD HH:MM`。每次运行从空状态开始。同来源同 ID 的相同事件会去重，冲突内容单独报告。

- `G1` 和 `G2` 是两个独立群的对话。`fact/*` 由调用方提供证据，用 `fact/health`、`fact/device`、`fact/git` 和 `fact/ci` 区分已知类型。来源标签本身无法认证证据。
- `devlog` 将结构化公开记录编码在 `text` 中，时间由回放补入。`devlog/card` 接收原生发布卡文本，回放使用显式合成的可信消息封装。`clock/morning` 和 `clock/evening` 触发早晚报时段。
- 每行返回判断、可空的拟发消息、证据、能力缺口、消息处置和实际执行情况。静默判断没有拟发消息。候选可在内部按明确的池或设备关联事件，同时保持各群历史独立。派修建议要求当前观测有新的可复现和未认领证据。后续观测可以更新原建议。排队事项重新取得新证据后才进入额度判断，每天最多五条建议，同时最多两条。
- 隔离环境无网，无宿主凭据，群发、真实派修和生产动作均不可执行。候选对输入文本运行确定性规则，分开跟踪 Dashboard 发布与故障，保留同来源的证据引用。采集明确验收达标后取消提醒。互动回复及外部工具核查标为未验证。`@RL秘书` 分支记录显式入口，回放不调用线上答复服务。

影子规则按明确的池或设备归属当前分句。引用、历史、假设和否定内容本身不触发告警。内部事故键保持稳定，外部渲染使用各来源自己的事项历史。恢复后复发可拟发新提醒，旧认领承诺失效。同时描述多个故障对象且无法唯一归属时，按范围待核实处理，需要拆分证据。规则依赖文本线索，未识别表达可能漏报。

### 2026 年 12 月 21 日基线观测

已只读查看 devlog 部署指南和近期记录。已安装的简报和核验模块与 #506 逐字节一致，通知器、看板和扫描脚本通过补丁反向检查。Systemd 显示 OpenClaw Gateway 正在运行，飞书十分钟采集、两分钟风险跟进、五分钟代码审查，以及工作日 09:30 和 18:30 定时器均在等待。三个已配置飞书群均要求 @。早报服务已有运行记录，检查时晚报定时器尚无上次触发记录。独立读取及推理套接字正在监听。现有跟进实现会核对风险回执、群和负责人后再处理。未验证真实飞书投递、模型结果、只读工具执行、旧 OpenClaw 定时任务回执或线上回复。

首轮冻结输入的 36 行均未触发基线结构化发布卡，其中 26 行为群自由文本，10 行为独立事实。独立本地测试实际执行了 #506 的公开记录采集、项目卡渲染、简报决定、去重和关闭恢复。测试消息封装及回执仅在内存中使用。

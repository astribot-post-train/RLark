# S1U roll call pilot

RLark orchestrates the operation through the existing Gateway pose route and S1U power service. The service keeps the last phase in the Node's `rlark.io/power.roll_call` report (the `roll_call` field in the `rlark.io/power` annotation). The device records request IDs by member Node UID in its existing persistent state volume. A restart cleans up an interrupted operation and never replays its movement. A close that overtakes a start records the ID as closed. Close can be retried while the device reports `stop_unconfirmed`. The existing stop-move control also interrupts a roll call.

## On the robot

The S1U power container looks for `/host/roll-call.sock`, which maps to `/run/rlark/s1u/roll-call.sock` on the host. It accepts only a root-owned Unix socket with no group or other permissions. Fleet's S1U device layer serves it (`fleet/robotics/robots/s1u/device/roll_call.py`) when the robot has a commissioned motion profile: the s1u-robot Addon's `rollCall` value, which the node tuner writes to the host's `/run/rlark/s1u/roll-call.json` before the device layer starts. Without it the robot reports `roll_call.available: false` and the console's button stays grey. One profile serves every robot; it is set after it was tried on one robot with a person at its emergency stop. Fleet's Orin lamp bridge blinks the lamp amber and says the robot's place and 我在 (四排一号 我在; its number while its place is not known) from the clips every robot shares (`scripts/deploy/robot/lamp_bridge/voice`), acknowledging each lamp read so the adapter's lease holds.

The adapter handles `POST /roll-call/v1` with JSON fields `action`, `request_id` and `node_uid`. It must return HTTP 200 and `{"ok":true}` only after verifying the requested action. Each request has a short client timeout. The adapter must scope effects to the exact operation and cancel outstanding or late actions after a stop.

| Action | Contract |
|---|---|
| `check` | Accepts the expected announcement `text`. Return `ready: true` only when the commissioned motion profile, control availability, and the lamp bridge's matching audio profile are ready. This request has no physical effects. |
| `nod` | After the node's Home gate, start nodding without end: only the head's pitch, slowly from where Home left it down to just short of its lowest and back, until the operation stops. On a stop or a lost lease the head comes back up to its start; a fault, an e-stop or lost control leaves it where it is. |
| `status` | Return booleans `nodding`, `signaling` and `speaking`. Renew only the currently active operation's hardware watchdog here. |
| `signal` | While nodding, request a temporary blinking amber override for the operation. The caller waits for `status` to confirm that the lamp bridge applied it before requesting speech. E-stop and fault indications take precedence. The override must release automatically if the client stops renewing it. |
| `speak` | Play the provided `text` once. Serialize playback and support cancelling its current audio. |
| `stop` | Block any later motion or sound for the ID, stop its running actions, and return the lamp to its prior owner. Return `stopped: true` only when the head is back and still and the lamp and the voice are confirmed off. Repeated requests and a stop before start are safe. |

The adapter must own a watchdog that stops motion and releases audio and lights if the coordinator dies or the local control, joint feedback, or safety checks become unavailable. The site must verify device feedback, the stop path at each stage and the lamp/voice behavior before enabling the pilot. The console can initiate a roll call. Operators can inspect or stop an identified request with `rlarkctl robot roll-call-status <name> <namespace> <node_uid>` and `rlarkctl robot stop-roll-call <name> <namespace> <node_uid> <request_id>`.

The request's `text` carries the registered robot ID exactly, which the bridge checks against its own robot; what is heard is the robot's place, from the `station` of `GET /power`. Both hyphenated IDs and IDs such as `s1u_083` are supported.

## 中文

RLark 通过现有机器人姿态接口执行点名，设备在节点注解 `rlark.io/power` 的 `roll_call` 字段上报阶段。请求 ID 与成员节点 UID 绑定，记录保存在电源服务已有的持久化卷中。关闭请求先于开启到达时，设备会记住该 ID 已关闭。设备服务重启只清理上次中断的操作，动作需要重新发起。停止未确认时可以重试关闭，现有「停止」也会中断点名。

请求里的 `text` 沿用登记编号的原始格式（支持连字符和 `s1u_083` 这样的下划线编号），灯桥用它核对是不是本机；念出来的是机器人的位置，来自 `GET /power` 的 `station`。

S1U 电源容器通过 `/host/roll-call.sock` 访问宿主机 `/run/rlark/s1u/roll-call.sock`，仅接受 root 所有且组和其他用户无访问权限的 Unix socket。Fleet 的 S1U 设备镜像复用 SDK 指令线程和 Run 控制锁执行动作，Orin 灯桥回报灯态和播报状态。动作由 s1u-robot Addon 的 `rollCall` 值给出，节点调优写到宿主机 `/run/rlark/s1u/roll-call.json`，Fleet 设备层读；没有它机器人报 `available: false`，按钮灰着。所有机器人共用一份，先在一台上有人守着急停验过再写。Orin 的灯光桥接让灯黄色闪烁，并用所有机器人共用的语音片段念“四排一号 我在”（没认出位置时念“S1U 编号 我在”）。接口及字段见上表。适配器按操作 ID 隔离请求，租约断开后停止动作和应答。急停和故障指示优先。回位后一直点头：只动头部俯仰，从直立慢慢低到最低处再抬回，直到关闭点名；关闭后头回到起始位置，急停、报错或失去控制时停在原处。点名不弹确认框。开启从现场控制台发起，查询和关闭可使用上面的两个 `rlarkctl` 命令。

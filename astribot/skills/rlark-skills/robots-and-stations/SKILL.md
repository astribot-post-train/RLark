---
name: robots-and-stations
description: 用 rlarkctl 接管/归还机器人（RLark 与厂商软件）、上电下电、启停驱动、整机重启、看相机和本体状态、占用和维修标记、场站记录。含机器人安全规则。
---

# 机器人和场站

先读 [rlarkctl-basics](../rlarkctl-basics/SKILL.md)。

## 规矩

- **不发运动指令。** 立刻回初始姿势由现场的人在控制台按一下起动，没有命令；命令只能停（`robot stop-move`）。`robot pose <节点> --desired=home` 不立刻起动，但机器人一空闲且就绪就会自己回位（可能就是现在），同样会动：只在用户明确要、且确认机器人周围没人时用。
- 下电：先停驱动（手臂慢慢落下），等 5 秒，再断电。`robot power off` 只说想要 off，机器人的电源服务按这个顺序做；不要自己拆成别的顺序。
- 接管会结束正在开着的官方遥操作（归还时按原样再启动）；接管、归还不动电机和驱动。
- 做之前读一次状态，做之后读回（命令会等机器人自己上报）。

## 看

```bash
rlarkctl robot list                                  # 谁拿着、电源、想要的电源、占用
rlarkctl robot list --select 'metadata.labels[rlark.io/robot-holder]=vendor'
rlarkctl station list --cluster-id <集群> --power-state ready
rlarkctl station summary
rlarkctl station body-state <节点>
rlarkctl station images <节点>
rlarkctl robot cameras <节点>
rlarkctl robot camera <节点> head --out head.jpg     # head torso wrist_left wrist_right wall
rlarkctl robot camera-stream <节点> head --fps 5 --out head.mjpeg
rlarkctl robot logs <节点>
rlarkctl node watch                                  # 节点变化流
```

## 接管、归还

```bash
rlarkctl robot takeover <节点>...                    # 逐台报阶段，等到真的换手
rlarkctl robot takeover --select spec.displayName~s1u-3 --timeout 40m
rlarkctl robot return <节点>...
```

停住时说明原因，再发一次同样的命令就是重试。有 Run 占用时归还会被拒绝。

## 电源、驱动

```bash
rlarkctl robot power on <节点>...                    # 上电
rlarkctl robot power driver-on <节点>...             # 启动驱动（没电就先上电）
rlarkctl robot power driver-off <节点>...
rlarkctl robot power off <节点>...
rlarkctl robot reboot <节点>                         # 整机重启；核对身份，只发一次，等到重新启动
rlarkctl robot stop-move <节点>...                   # 停住回位，不问
```

Run 占着的机器人也照做（RLark 权限最高）：先把占用从设备层收回、等 Run 的会话释放，再动手；在 Run 占用时下电或关驱动，这个 Run 要等再上电（或换别的 Run）才拿回机器人。回位同样打断 Run，走完把占用还给它。

超时是“没确认”，不是“没做”：看 `robot list` 的 POWER 和报出的等待原因（急停、故障、等设备层释放 Run 的会话）。刚下电约 10 秒内不能再上电。

## 占用、标记、工位

```bash
rlarkctl robot claim <节点> --holder <持有者> --job <job> --lease-seconds 120   # 要自己续租：--renew true
rlarkctl robot release <节点> --holder <持有者>      # 别人的：--force true --reason '…'
rlarkctl robot restart-driver <节点> --holder <持有者> --level driver           # 持有占用的 Run 用
rlarkctl robot mark <节点> --mark repair --reason '…'   # 占着它的 Run 会失去它
rlarkctl robot mark <节点> --mark=                   # 清掉
rlarkctl robot station <节点> 336
```

## 位置标签（AprilTag）

标签按「排-号」对应位置，不对应机器人；贴在站在那里的机器人夹爪上，左右手不同，看到标签就知道它在哪。机器人用头部相机认出双手的标签，自己把位置写到节点（`rlark.io/place`），换了位置换贴即可。打印选 100%，不要“适应页面”。

```bash
rlarkctl robot place-tags                            # 每个位置左右手的 ID；--rows 排数（默认 24）
rlarkctl robot place-tags-pdf --out grippers.pdf
rlarkctl robot place <节点> 2-3                      # 只给认不出标签的机器人（如头部相机坏了）手填；"" 清掉
rlarkctl robot desk-pdf --out desk.pdf               # 桌面标定板，一页，所有位置共用
```

## 相机标定

标定由占着机器人的 Run 做（Fleet 的 `robot.calibrate()`），会动手臂。合格的机器人 `robot list` 的 CALIBRATED 有日期。归还厂商再接回来，生效的那一轮会在一分钟内自动放回，不用重标；期间换过或碰过相机的要清掉重标。

```bash
rlarkctl robot calibrations <节点>                   # 最近 50 轮
rlarkctl robot calibration <节点> <id> -o json       # 一轮的结果和每个姿势
rlarkctl robot calibration-picture <节点> <id> <姿势> <图名> --out x.jpg
rlarkctl robot set-calibration <节点> ""             # 换过或碰过相机：清掉，机器人算没标定
rlarkctl robot set-calibration <节点> <id>           # 让以前的一轮重新生效
```

## 场站记录

```bash
rlarkctl station get <节点>
rlarkctl station delete <节点> --cluster-id <集群>   # 已移除、冲突或从没上报的
rlarkctl station forget-conflict <节点> --cluster-id <集群> --record-uid <metadata.uid>
rlarkctl machine rejoin <机器> --cluster-id <集群> --wait   # 离线机器人重接
rlarkctl robotmodel list
```

接口和机制：`astribot/docs/architecture.md`（s1u-robot）、`astribot/docs/troubleshooting.md`。

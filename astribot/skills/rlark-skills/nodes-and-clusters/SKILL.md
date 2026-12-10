---
name: nodes-and-clusters
description: 用 rlarkctl 查看、封锁、排空、移除节点，改节点标签和元数据，管理集群（封锁、下架、删除、类型、显示名），新建集群。
---

# 节点和集群

先读 [rlarkctl-basics](../rlarkctl-basics/SKILL.md)。

## 节点

```bash
rlarkctl node list --select status.phase!=Online
rlarkctl node get <节点> -o yaml
rlarkctl node network <节点>                         # 隧道地址、链路
rlarkctl node site-list --cluster-id <集群>          # 身份、链路、时钟
rlarkctl node cordon <节点>...
rlarkctl node uncordon <节点>...                     # 也取消排空（控制台的批量解封只改调度，不取消排空）
rlarkctl node drain <节点>                           # 停掉上面的任务；之后要显式启动 Job
rlarkctl node undrain <节点>
rlarkctl node recover <节点>
rlarkctl node display-name <节点> '名字'
rlarkctl node label <节点> key=value old-            # 数据面 Node 的标签
rlarkctl node annotate <节点> rlark.io/city=shenzhen rlark.io/gpu-model=A100 rlark.io/device-model-
```

`label`、`annotate` 照写任何键：`rlark.io/` 下的系统键会重启、断电或取消纳管机器，用对应的命令，不用这两条写。

管理元数据的键：`rlark.io/city`、`rlark.io/gpu-model`、`rlark.io/device-model`、`rlark.io/node-category-cloud|edge|robot`；`键-` 是去掉。

## 移除节点

```bash
rlarkctl node remove <节点>...                       # 列出会停的任务，问，等到 Succeeded/Blocked/Failed
rlarkctl node remove <名字> --cluster-id <集群>      # RLark 没有它的 Node 时按名字清
rlarkctl node operations --cluster-id <集群>
rlarkctl node operation <操作名> --cluster-id <集群>
```

机器人先下电（手臂落下），机器会被重置。`node forget` 只删管理面的 Node 记录（控制台的“取消纳管”），机器还在集群里。未纳管的：`node unmanaged`、`node manage <agent_id> <节点>`、`node unmanage <agent_id> <节点>`。

## 集群

```bash
rlarkctl cluster list
rlarkctl cluster get <集群>
rlarkctl cluster cordon|uncordon|drain|undrain <集群>
rlarkctl cluster delist <集群>
rlarkctl cluster restore <集群>
rlarkctl cluster delete <集群>
rlarkctl cluster type <集群> robot
rlarkctl cluster display-name <集群> '名字'
rlarkctl cluster node-agents <集群> --enabled true --image <镜像@摘要>
```

`node-agents` 替换整个声明：`--enabled false` 删掉全部节点 agent；没给的 `nodeSelector`（没有就是全部纳管节点）、`rollout` 会丢，先 `cluster get` 看 `nodeAgents`，`rollout` 用 `-d` 带上。

## 新建集群

```bash
rlarkctl provision create --type gpu --site <站点> --address <IP> --user <用户> --wait   # 密码在终端输入
rlarkctl provision create-by-code --type gpu --site <站点> --node-name <节点>
rlarkctl provision code <记录> --out code.json
rlarkctl provision list
rlarkctl provision retry <记录> --user <用户> --wait
rlarkctl provision clear <记录> --machine-gone true
rlarkctl provision migration-candidates <记录>       # 历史归属：预览，再 migrate-ownership -f
```

流程和排障：`astribot/docs/install-join.md`、`astribot/docs/legacy-provision-migration.zh.md`。

---
name: jobs
description: 用 rlarkctl 提交、查看、等待、停止、重启、批量清理 RLark 的 Job、Task、Workflow，看日志，进 Worker 终端，上传下载文件。
---

# Job、Task、Workflow、Worker

先读 [rlarkctl-basics](../rlarkctl-basics/SKILL.md)。

```bash
rlarkctl job list --tag-selector team=a              # 含归档的
rlarkctl job get <job> -o yaml
rlarkctl job create -f job.yaml --wait               # 先问（会替换同名的归档 Job），等到 Running/Succeeded；Failed、Stopped 报错
rlarkctl job wait <job> --until Succeeded --timeout 4h
rlarkctl job stop <job>... --wait
rlarkctl job start <job> --wait                      # 归档的也从这里启动
rlarkctl job restart <job> --wait                    # 等到重启后的 Worker；job wait 会把重启前的阶段当结果
rlarkctl job clean-start <job>                       # 失败的：停、等 Worker 清完、再启动
rlarkctl job delete --select status.phase=Stopped --select metadata.name~smoke
rlarkctl job display-name <job> '新名字'
rlarkctl job set-tags <job> team=a kind=train,eval   # 整体替换
rlarkctl job patch <job> -d '{"spec":{…}}'
```

改一个 Job：`rlarkctl job get <job> -o json > j.json`，改，`rlarkctl job replace <job> -f j.json`。克隆：删掉 `metadata` 里除名字和标签外的字段、换名字，`job create -f`。

## 日志

```bash
rlarkctl job logs <job> --since 1h --task <job>-<角色> --pod <worker> --follow
rlarkctl job logs <job> --from 2026-12-01T00:00:00Z --to 2026-12-01T01:00:00Z --csv > logs.csv
rlarkctl job log-values <job> --label pod --from 2026-12-01T00:00:00Z
```

没有日志后端时给的是 Pod 自己最近的日志。

## Worker

```bash
rlarkctl pod list --label-selector 'rlark.io/task-name in (<job>-learner,<job>-env)'
rlarkctl pod events <pod>
rlarkctl pod terminal <pod>                          # 交互；--container、--command 可换
echo 'nvidia-smi' | rlarkctl pod terminal <pod>      # 非交互：输入跑完就退出，退出码不为 0 时报错
rlarkctl pod upload <pod> ./file [/路径]              # 会覆盖，先问
rlarkctl pod download <pod> /路径 [./file]
```

`<pod>` 是 `pod list` 的 NAME（Pod 对象名），不是集群里的 Pod 名。

## 其它

```bash
rlarkctl task list --label-selector rlinf.io/job=<job>
rlarkctl task get <task> --namespace <集群命名空间>
rlarkctl workflow list
rlarkctl workflow stop <workflow>
rlarkctl domain list
rlarkctl domain create <domain> --cidr 10.244.0.0/16
rlarkctl image list
```

停、重启、删除会结束 Worker：先 `job list` 核对是不是别人在用的。

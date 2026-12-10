---
name: addons-and-upgrades
description: 用 rlarkctl 查看、安装、改配置、升级、卸载 RLark 的 Addon，以及升级各集群 agent（升级任务）和看系统设置。
---

# Addon、升级、系统设置

先读 [rlarkctl-basics](../rlarkctl-basics/SKILL.md)。

```bash
rlarkctl addon catalog
rlarkctl addon show <名字>                           # 参数和默认值
rlarkctl addon list --cluster <集群>
rlarkctl addon get <集群> <名字>
rlarkctl addon install <集群> --addon-name <名字> --version <版本> --values a=b,c=d
rlarkctl addon configure <集群> <名字> --values a=b  # 其余取值和版本不动
rlarkctl addon configure <集群> <名字> --version <版本>
rlarkctl addon remove <集群> <名字>
rlarkctl wait /api/v1/clusters/<集群>/addons/<名字> --field data.status.phase --until Ready --fail Failed
```

控制台的“保存配置”总会升到目录里的版本，并丢掉目录参数以外的取值；`addon configure` 不会。已发布的 Addon 版本内容不可变，见 `astribot/README.md`。发布带的 Addon 由 `release apply` 管，手工改的会在下次上线被改回去。

## 升级 agent

```bash
rlarkctl upgrade create --image <镜像@摘要> --cluster-names a,b --concurrency 1 --wait
rlarkctl upgrade list
rlarkctl upgrade get <名字>
rlarkctl upgrade delete <名字>
```

不给集群会被服务器当成全部集群，所以命令拒绝空的 `--cluster-names`；要全部就写 `--all`，它把现有集群逐个列进请求，问的时候列出集群和镜像。

## 系统设置

```bash
rlarkctl systemconfig get
rlarkctl systemconfig set --jump-host <主机> --jump-port <端口>   # ssh、log 各段整体替换
rlarkctl systemconfig set -f log.yaml                # 日志后端：{log:{backend,config:{…}}}，文件不进仓库
rlarkctl systemconfig api-reference
```

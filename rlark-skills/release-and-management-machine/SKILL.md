---
name: release-and-management-machine
description: RLark 的构建、上线、回退，管理机上的只读查询（rlarkctl release kubectl、kc.sh、q.sh）、rlarkadm、登记集群。指向 astribot/docs，不重复。
---

# 上线和管理机

命令在管理机（`astribot/docs/troubleshooting.md` 的“管理机”）的 `astribot/release/` 下跑，用发布自己的身份，不用 `rlarkctl login`。

```bash
rlarkctl release apply -e environments/live.yaml -r releases/<名字>.yaml --tree <rlark.tar> --dry-run
rlarkctl release apply -e environments/live.yaml -r releases/<名字>.yaml --tree <rlark.tar>
rlarkctl release apply -e environments/live.yaml --to <运行记录>-before.json --back
rlarkctl release candidate --help
rlarkctl release copy --help
rlarkctl release source --help
rlarkctl release archive --help
rlarkctl release credential --help
rlarkctl station register --help                     # 登记不是 Gateway 建的集群
rlarkadm identity --help                             # kcp 各组件的身份
rlarkadm install --help
rlarkadm upgrade --help
```

怎么构建、快速上线、13 个阶段、上线后看什么、回退：`astribot/docs/release.md`。

## 只读查询

```bash
rlarkctl release kubectl -e environments/live.yaml --cluster <集群> -- get pods -A
~/rl/management/kc.sh <集群> get pods -A             # 上一条的短写
~/rl/management/q.sh rlark-gateway /apis/rlinf.io/v1alpha1/clusters   # 以某组件的身份从 kcp 读一条路径
```

只读账号读不了 Secret。`kc.sh`、`q.sh` 是管理机上的便利脚本，不在仓库里。平时的查询先用 `rlarkctl` 的分组命令（不用登管理机）；这些只用来看 RLark 接口之外的东西（Pod 事件、组件日志、Addon 渲染结果）。

- 不在成员集群里 `kubectl apply/create/delete`；改 RLark 自己的对象。
- 不改 `control-plane.env`、compose：由发布写。
- 排障表和日志在哪：`astribot/docs/troubleshooting.md`。

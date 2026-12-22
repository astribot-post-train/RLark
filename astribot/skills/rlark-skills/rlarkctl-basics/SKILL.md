---
name: rlarkctl-basics
description: 用 rlarkctl 命令行操作 RLark（代替在控制台点和 computer use）的入口：构建、登录、地址和令牌、通用 api 命令、列表筛选、等待、确认和安全规则。做任何 RLark 操作前先读这一份。
---

# rlarkctl 基础

控制台上的操作都有 `rlarkctl` 命令，按页面分组（`rlarkctl --help`，`rlarkctl <组> --help`，`rlarkctl <组> <命令> --help`；帮助里写着它发的方法和路径）。不要为这些事去开浏览器。

## 构建

```bash
cd apps/rlark && go build -o ~/bin/rlarkctl ./cmd/rlarkctl
```

发布里的同一个程序在管理机和 rlark-server 镜像里。程序自己打印的名字是 `rlark-server-cli`。

## 登录和地址

```bash
rlarkctl login --url http://<控制台地址>        # 在终端输入用户和密码；密码没有参数也没有环境变量
rlarkctl user me                                # 我是谁、什么角色
rlarkctl logout
rlarkctl login --url http://<Gateway 地址> --token-file <文件>   # 服务账号令牌，只有 Gateway 直连认
```

- 会话（默认 7 天）存在 `~/.config/rlarkctl/config.json`（0600，`RLARKCTL_CONFIG` 可换），只发给登录的那个地址。别人可读时拒绝使用。
- 也可以用 `RLARKCTL_URL`、`RLARKCTL_TOKEN` 或每条命令的 `--url`、`--token-file`。
- 控制台地址认 IAM 会话；Gateway 直连认服务账号令牌。`user` 这一组（用户、会话、审计）只有控制台地址有。
- **Claude 不代人输入密码**，也不从浏览器（sessionStorage、cookie）里取令牌：没登录就请用户自己跑 `rlarkctl login`。

## 通用命令

```bash
rlarkctl api GET /api/v1/rlinf.io/v1alpha1/jobs -q labelSelector=team=a -o json
rlarkctl api PATCH /api/v1/rlinf.io/v1alpha1/jobs/<名字> -d '{"spec":{"suspended":true}}'
rlarkctl api POST <路径> -f body.yaml             # JSON 或 YAML；-f - 从标准输入
rlarkctl api GET /api/v1/station/node-events      # 流，一行一个 JSON
rlarkctl wait <路径> --field status.phase --until Succeeded --fail Failed --timeout 30m
```

`api` 到得了每一个接口，除 GET 外都先问（没有终端要 `--yes`）。能用分组命令就不用它：分组命令补上节点的命名空间、集群，会问、会等。

## 列表、筛选、输出

```bash
rlarkctl job list --select status.phase=Failed --select metadata.name~smoke
rlarkctl job stop --select metadata.name~smoke --select status.phase=Running   # 先列出要停的，再问
rlarkctl robot list -o json
```

- 列表默认是表格，`-o json|yaml` 是全部字段；`--select <路径>=值`、`!=`、`~部分`，可重复，全部成立才选中。路径和值两边不留空格，`~` 后不能空；动作命令还拒绝没有一行有的路径。标签这样写：`metadata.labels[rlark.io/power-state]=ready`。
- 名字后面带 `<name...>` 的命令可以一次给多个，或用 `--select` 从本组 list 里选。
- 列表自动翻完所有页；给了 `--limit` 就只取那一页。
- 节点命令自己按名字找命名空间和集群；重名时给 `--namespace` 或 `--cluster-id`（命令有哪个给哪个）；`--select` 选中的行自带命名空间，`node list`、`robot list` 没有标签选择器，用 `--select`。

## 请求体和秘密

- 字段都是参数（`--cluster-id`、`--values a=b,c=d`）；复杂的用 `-f 文件` 或 `-d '…'`（JSON/YAML），参数盖在它上面；请求体里的对象名和命令行的不一致时拒绝。
- 密码类字段在终端输入，或 `--<字段>-file`。不写在命令行里。
- 回答里有秘密的命令（证书、服务账号令牌、入网码、仓库密码、签名地址）必须给 `--out <新文件>`（0600），`--out -` 才打印。Claude 不用 `--out -`，也不读这些文件的内容。

## 安全规则

- **除了读，每条命令都先说要对什么做什么（对象、参数、请求体，秘密不显示），在终端等整行的 `yes`**；没有终端时要 `--yes`。不问的只有：新建且不动别的（`provision create-by-code`、`storage create`、`domain create`、`sshkey add`、`secret create`、`user create`）、启动（`job start`、`workflow start`）、占用和续租（`robot claim`）、停住移动（`robot stop-move`）、只看的（`network scan`），以及 `login`、`logout`、`pod terminal`。`--help` 里写着不问的理由。**`--yes` 只在用户已经明确要这个动作、对象也核对过时用**：先跑同样 `--select` 的 list。
- **不发运动指令**：立刻回位没有命令（`robot pose --desired=home` 是让机器人空闲且就绪时自己回位，也会动，提问里写明），`api` 对 `robots/pose` 也只放行 `stop`——起动要人在机器人旁边、手在急停上，在控制台按。`robot stop-move` 只停。
- 下电一律先停驱动（手臂慢慢落下）、等 5 秒、再断电；`robot power off` 由机器人的电源服务按这个顺序做。
- 接管会结束正在开着的官方遥操作。
- 负载只以 RLark Job 提交，不绕过 RLark 去 `kubectl apply`。

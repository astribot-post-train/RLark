# 构建和上线

发布在管理机（数采场的 5090，192.168.60.173，ssh 别名 `5090`，用 sudo）上构建和上线，不经 CI。

## 文件

| 文件 | 是什么 |
|---|---|
| `astribot/release/build.sh` | 在工作站执行：把提交的树（`git archive`）送到管理机 `/var/lib/rlark/release/builds/<名字>/`，由树里的 `run.sh` 构建；构建完把发布文件拷回 `releases/` |
| `astribot/release/run.sh` | 在管理机上构建（见下） |
| `astribot/release/images` | 要构建的镜像：仓库、Dockerfile、它是发布里的哪些组件、BuildKit 参数 |
| `astribot/release/mirror` | 构建要用的公网底座镜像，按摘要拷进站点仓库的 `mirror/…` |
| `astribot/release/pinned.yaml` | 不由本树构建的镜像（按摘要）和各集群都一样的 Addon 取值；`installer` 列出打进安装包的镜像 |
| `astribot/release/releases/<名字>.yaml` | 一个发布：`source`（RLark 和 Fleet 的提交）、`images`（组件 → 摘要）、`addons`（版本、取值、`after` 顺序） |
| `astribot/release/environments/live.yaml` | 现网：用哪个发布、管理面身份、控制面 compose 的位置和取值、Station 的安装包目录和入网地址、安装器底座、两个仓库、运行记录目录 |
| `apps/rlark/astribot/release/stages.yaml` | 上线的阶段、顺序、检查 |
| `astribot/release/control-plane/rlark.compose.yaml` | 控制面服务（含 Station API、station-controller）和默认关闭的 MediaMTX 单站 profile |
| `astribot/release/member-rbac.yaml` | 每个成员集群里发布和只读账号的 RBAC |

## 整套构建

```bash
astribot/release/build.sh <RLark 提交> <Fleet 提交（40 位）>   # 发布 ci-<r7>-<f7>
astribot/release/build.sh base <RLark 提交>                      # 安装器底座（换 Kubernetes 版本时）
```

`run.sh release` 依次：
1. 缺的底座镜像拷进站点仓库 `mirror/…`；
2. 跑测试（`Dockerfile.test` 和 `s1u-robot` 的 test target），按 `images` 构建并推进 `127.0.0.1:5443`；
3. 从 rlark-server 镜像里取出这次的 `rlarkctl`；
4. 安装包和升级包（`installer-live`、`rlark/node-bootstrap`），底座是 `live.yaml` 的 `installer.base`；
5. Fleet 的镜像（`fleet-robot`、`fleet-run-gpu`）从金山云仓库按摘要拷进站点仓库；Fleet 提交和上一发布相同就沿用；
6. `rlarkctl release candidate` 写发布文件；
7. 这次构建的镜像按摘要拷进金山云仓库（`rlarkctl release copy --to source`）。

- 同一时间只有一个构建（锁 `/var/lib/rlark/release/builds/lock`）。日志 `<构建目录>/build.log`，每步还有自己的 `*.log`。
- 构建在 BuildKit 容器里，默认 6 GB 内存、4 核、并行 2；内存不够时等最多 120 分钟。`BUILD_MEMORY`、`BUILD_RESERVE`、`BUILD_CPUS`、`BUILD_PARALLELISM`、`BUILD_WAIT` 可改。
- 镜像里的时间戳都是 0：内容不变，镜像摘要就不变。
- Portal 镜像构建复用正式测试的 BuildKit npm 下载缓存，安装仍以 lockfile 和完整性校验为准。
- 构建时间长，在 tmux 里跑。

控制台默认构建 `VITE_STATION_WHEP=0`。预生产单站构建可将 `VITE_STATION_WHEP=1` 与 `VITE_STATION_WHEP_NODES=<精确节点名>` 传给 `build.sh`；没有节点 allowlist 时构建会拒绝启用。MediaMTX profile、Gateway 凭据文件、站点网络配置和回滚步骤见[单站灰度指南](camera/mediamtx-rollout.zh-CN.md)。

## 快速上线（只换改了的镜像）

改动只涉及一两个程序时，不跑整套构建。改动碰到 `astribot/station/bootstrap/` 或 `pinned.yaml` 的 `installer` 时不适用：`installer-live` 只有整套构建会重做，快速上线沿用上一个发布的安装包。

前两步在工作站，其余在管理机上以 root（发布身份的 kubeconfig 在 `/home/server/rl/management/runtime` 下，见 `live.yaml`）：

1. 跑全量测试（[README](../README.md) 的命令）。
2. 只构建改了源码的镜像，推进管理机的 `127.0.0.1:5443`，记下摘要。一个程序的改动可以把新编译的二进制叠在现网镜像上（`FROM <现网镜像>@sha256:…` 加一行 `COPY`）。注意 `rlark/agent` 一个镜像是六个组件（见 `images`），只给改了的组件换摘要。
3. 树送到管理机并解开（发布文件的 `source.rlark` 必须是这个提交，`apply` 会核对）：
   ```bash
   W=/var/lib/rlark/release/builds/<名字>
   ssh 5090 sudo mkdir -p $W/rlark
   git archive <提交> | ssh 5090 sudo tee $W/rlark.tar >/dev/null
   ssh 5090 sudo tar -C $W/rlark -xf $W/rlark.tar
   ```
4. 按这个提交编译 `rlarkctl`（`cd apps/rlark && go build -o rlarkctl ./cmd/rlarkctl`；这个提交不含 a4e1f7a 时，换成含它的提交，见“上线”），拷到 `$W/rlarkctl`。Addon 目录编在 `rlarkctl` 里，用旧的会发布旧的 Addon 版本或报某版本没发布过。
5. 在管理机 `$W/rlark/astribot/release` 下（这个提交不含 a4e1f7a 时，用编译 `rlarkctl` 的那个提交的 `astribot/release/`，`--tree` 仍是 `$W/rlark.tar`），从上一个发布生成新的：
   ```bash
   $W/rlarkctl release candidate --base releases/<上一个>.yaml --tree $W/rlark.tar --name ci-<r7>-<f7> \
     --fleet <Fleet 提交> --image <组件>=registry.rlark.internal:5443/<仓库>@sha256:<摘要> ...
   $W/rlarkctl release copy -e environments/live.yaml --to source <新镜像>...
   ```
   没给 `--image` 的组件（包括 `installer-live`）沿用上一个发布的镜像；Addon 版本取树里的。
   控制面的组件也可以只推管理机的 `localhost:5555`，`--image <组件>=localhost:5555/<仓库>@sha256:…`：`images` 阶段不管别的仓库的镜像，`release copy` 也不带它们。
6. 同一目录照常 `apply`（下一节），发布文件拷回工作站提交。

## 要和 Fleet 一起上线的改动

`s1u-robot` 的 `bodies.json`（每种机体有哪几路相机）是相机服务和 Fleet 设备层共用的清单：设备层发现自己 `configs/robots` 的相机和它不一样就拒绝启动。所以改了相机清单或相机接口的 `s1u-robot` 版本，必须和对应的 Fleet 设备层镜像（`deviceImage`）在同一次 `apply` 里上线，先上哪一边，另一边都会起不来。

- `s1u-robot` v1.7.0（相机归 RLark）：`bodies.json` 加了 `torso`，`video` 容器换成相机服务（端口 18891），`/services/s1u-video.sock`、`/viewers`、WebRTC 和 `orin` 读的 `/run/rlark/s1u/camera-reset-request` 都没有了。它要的 Fleet 是相机那次改动之后的 main：`torso` 是录制相机，设备层不再重启相机驱动、不再调 `camera_control_command`，Dashboard 经 Gateway 看相机。发布文件里 `deviceImage` 换成按那个 Fleet 提交构建的镜像、`--fleet` 写那个提交，和这个 Addon 版本一起 `apply`。Fleet main 还在 50d1eb37 时不要上这个版本。
- `s1u-robot` v1.7.1（相机恢复按相机走）：每路相机各自的恢复阶梯；USB 复位后 5 分钟内又停即疑似硬件、直接 stuck；stuck 的相机只在机器人空闲（`/run/rlark/in-use` 为空）时每小时重启一次驱动，`video` 容器因此只读挂载 `/run/rlark/in-use`；stuck 带 `orin` 采的诊断，每路相机带 USB 位置和改接建议。清单变了（新挂载），所以 `rlarkctl` 和 agent 镜像要按这个提交重建（Addon 目录编译在里面）。不依赖 Fleet 的改动。

- `s1u-robot` v1.7.2（Run 里重启、时钟）：电源容器执行认领者经 Gateway `POST nodes/{name}/robot-restart` 要的重启，只在每个在用标记都写着该 Run（`... Run <id> ...`）时做，所以要和在用标记写明 Run 的 Fleet 设备层（`deviceImage`）同一次 `apply`，旧设备层的标记会让重启以“in use by others”失败（不动机器人）。`clock` 容器只读挂载 `/run/rlark/in-use`，只在驱动停、没认领、没在用时跳；`timeSource` 由 `pinned.yaml` 带来（`time.rlark.internal`，每个站点在 SiteNetwork `names` 里指到本站 Hub；`clock` 容器挂机器自己的 `/etc/hosts`，Hub 换地址只改 `names`，不用重启 Pod）。新的 Gateway 和 agent（`rlark/agent`）同一次上线：agent 把管理面的 `rlark.io/robot-restart` 和 Station 标记 `rlark.io/station-mark-set` 带到成员集群的节点上（机器人灯的停用/维修从这里读）。重启在设备层还有会话时（`s1u-device` 标记在）失败，Fleet Runner 先排空会话再请求。

- `s1u-robot` v1.7.3 提供本体快照与相机采集时间戳。与包含本体接口的 Gateway 和控制台配套发布。旧 Addon 仍可提供相机画面，页面在缺少采集时间戳时将端到端延迟显示为「—」。正式发布保持现有按空闲逐台替换策略，首台验证关节、末端位姿、两路相机、FPS 和延迟后再继续观察其余节点。

- `s1u-robot` v1.7.4（发件箱；v1.7.3 这个版本号 11-26 14:55 已被一次没进仓库的构建发布到机器人集群，内容和 v1.7.2 相同，一个版本号只有一份内容，所以跳过）：多一个 `episodes` 容器（`deviceImage` 的 `/device/start --episodes`，Fleet 952cd5e9 起才有这个入口），所以 `deviceImage` 要换成那之后的 Fleet 镜像，同一次 `apply`；场站的 `fleet-episode-relay`（下一节）也在这次里装上，机器人的发件箱把 episode 发给它。Pod 的内存上限合计 5888 MiB，正好是节点规格给 Pod 的 6144 MiB 减去留给集群自己 Pod 的 256 MiB：`episodes` 的上限因此是 832 MiB（编码峰值 0.55 GiB）；再给它加内存要先提高节点规格的 `S1U_KUBERNETES_MEMORY_MIB`（每台机器人重启一次 kubelet）。

- `s1u-robot` v1.7.5 使用新的不可变 Addon 包发布相机 RTSP 参数，默认关闭。现网站点的 `fleet-episode-relay` 保持经核对的现有镜像摘要，独立于机器人 `deviceImage`。

- `s1u-robot` v1.9.2（三处修复，不依赖 Fleet）：电源容器读在用标记时，列出后、读之前被删掉的标记文件跳过（以前 FileNotFoundError 让容器崩溃重启）；时钟差 100 ms 以上的跳一次不再受 `reboot` 管，`never` 的站点里没人认领、没在用的机器人也停驱动、跳、再按期望拉回（只降到上电），跳之前有 Run 认领或在用标记出现就立刻放开租约、等 Run 结束再跳（不等 120 s 超时，机器人在 Run 开始时就能确认）；相机恢复里卡住相机的每小时重启只在厂商服务失败时才缩到 45 秒，不再因为“全部一起断”的重启而缩短，两者不再互相触发。电源服务也和 tuner、Orin、时钟一样只跑在 Pod 的 CPU（`S1U_KUBERNETES_CPUS`，16-19）上，不再落到 SDK 核和设备层的 CPU（VR 与录帧线程）。要重建 `rlark/s1u-robot` 镜像（`astribot/s1u` 的 `power.py`、`node_tuner.py`、`cameras.py`），Addon 版本 v1.9.2 编在 `rlarkctl` 和 agent 镜像里：快速上线 `--image s1u-robot=…`，`rlarkctl` 按这个提交编译；`addons` 阶段所有机器人一起换。

## Station 的两个服务

`station-api`、`station-controller` 是控制面 compose 里的两个宿主机网络容器，和 gateway 一样由发布换镜像和定义。它们在成员集群之前就要有，所以第一次不靠 `apply`（`apply` 要读每个成员集群），在管理机上备好下面的文件后直接起：

1. 身份：`rlarkadm identity issue --kcp-kubeconfig <kcp 本次启动写的 admin.kubeconfig> --kcp-server https://172.18.0.2:6443 --output-dir ${R}/identity --station`。kcp 里的账号和 RBAC（`astribot/station/deploy/management-rbac.yaml`）由 `crds-rbac` 阶段维护。
2. 服务证书 `${R}/station-api-tls/{tls.crt,tls.key}`：SAN 含隧道地址和 `station.bootstrapURL` 的地址，由成员集群已信任的 CA 签；CA 本身放在 `${STATION_BOOTSTRAP_DIR}/ca.crt` 和 `${R}/station-network-summary/station-ca.crt`。
3. Gateway 凭据 `${R}/station-service-credential/token`（Gateway 挂的同一份）。
4. 安装包：发布文件里 `installer-live` 的那份，放在 `${STATION_BOOTSTRAP_DIR}/<installer-live 的完整镜像引用>`（引用里的 `/` 就是目录）。以后每次发布由 `station-api` 阶段从 `registry.source` 取来放好。
5. env 文件加上 `STATION_BOOTSTRAP_DIR`、`STATION_INSTALLER`（同一个引用）、`STATION_API_IMAGE`、`STATION_CONTROLLER_IMAGE`，再 `docker compose -p rlark -f rlark.compose.yaml --env-file control-plane.env up -d --no-deps station-controller station-api`。

控制面的镜像从管理机自己的 `localhost:5555` 拉（`controlPlane.images`），发布前把 `rlark/agent`、`rlark/rlark-ui`、`rlark/station-controller` 按摘要推进去，缺了停在 `prewarm`。
以前在成员集群 `station-system` 里的 Deployment `station-api`、`station-controller` 不再由发布管，留着会和这两个容器争用（controller 有 kcp 里的 leader 租约，不会同时干活）：随那个集群一起删。

## 站点自己装的 Addon（`live.yaml` 的 `addons`）

发布只更新一个集群里已经装了的 Addon。要由发布在某个集群里装上、并一直按站点的取值保持的 Addon，写在环境文件里：

```yaml
addons:
  <集群>:
    <Addon>: {<参数>: <站点的取值>, ...}
```

发布里有这个 Addon（`releases/<名字>.yaml` 的 `addons`，带版本和随发布走的取值，比如镜像）时，`addons` 阶段在这个集群里装上它（计划里一行 `<集群>/<Addon>: install <版本>`），之后每次运行把这里写的取值和发布的取值对到现网。控制台里装的 Addon 不用写在这里。

- `fleet-episode-relay`（场站 episode 中继，Fleet 的 `fleet.workers.relay_service`）：镜像是发布的 `fleet-robot`；站点的取值是所在节点（`nodeSelector`）、卷大小（`volumeSize`，建好后不能改）、拉镜像的账号。现在在机器人集群的管理机节点上（机器人经 `10.254.240.1:8030` 访问）；搬到场地缓存机时改 `nodeSelector`（和那台机器所在的集群），原节点上的卷和里面没转走的 episode 留在原地。
- `node-ingress-shaping`（节点入向整形，v0.1.0）：镜像随发布（`pinned.yaml` 的 `registry-trust` busybox，每个节点从安装包就有），不用构建。站点的取值是要整形的节点（`nodeSelector`）、入向速率（`ingressRate`，略低于云给的下行带宽）、可选的出向速率、网卡和不整形的网段（`exempt`，同一网卡上的云内网）。给百度推理节点装时写在这里的 `rlark-baidu-5090` 下（例如 `nodeSelector: kubernetes.io/os=linux`、`ingressRate: 184mbit`，`exempt` 写百度 VPC 的网段），下一次 `apply` 的 `addons` 阶段装上；等不及发布时经 Gateway `PUT /api/v1/clusters/rlark-baidu-5090/addons/node-ingress-shaping` 用同样的取值装，之后补进这里。要 Gateway 和 `rlarkctl` 的 Addon 目录有 v0.1.0（按这个提交的 Gateway，或把 `catalog/node-ingress-shaping` 放进管理机的 `addons/node-ingress-shaping-v0.1.0`）。装上后看 Pod 日志：一行 `ingress at … through ifb-ingress`；`cake was refused` 说明节点内核没有 `sch_cake`、用的是 htb 加 fq_codel。
- `node-kernel`（节点内核参数，v0.1.0）：镜像随发布（`pinned.yaml` 的 `registry-trust` busybox），不用构建。站点的取值是节点（`nodeSelector`）、模块（`modules`，空格分隔）和 sysctl（`sysctls`，`key=value` 用英文分号分隔，值按 `sysctl -n` 读回的写法）。relay 主机（机器人集群的 server008）：`rlark-robot-s1u-01` 下 `nodeSelector: kubernetes.io/hostname=server008`、`modules: tcp_bbr`、`sysctls: net.ipv4.tcp_congestion_control=bbr;net.ipv4.tcp_allowed_congestion_control=reno cubic bbr`。等不及发布时 `rlarkctl addon install` 用同样的取值装（Gateway 的 Addon 目录要有 v0.1.0：按这个提交的 Gateway，或把 `catalog/node-kernel` 放进管理机的 `addons/node-kernel-v0.1.0`）。装上后 Pod 日志一行 `modules: … sysctls: …`，Pod 就绪即全部读回一致。
- `node-ssh-keys`（节点 SSH 公钥，v0.1.1）：镜像随发布（`pinned.yaml` 的 `registry-trust` busybox 和 kubectl），不用构建。站点的取值只有 `accounts`（人登录用的账户，空格分隔）：机器人集群（server008）`server`，东莞开发 `alexfu cailiang`，东莞编码 `baidu`，深圳和金山云 `root`；百度已交还，不装。v0.1.1 起避开容器节点（标签 `rlark.io/container-node`，container-node 建 Node 时带上；这个提交之前建的容器节点用 `rlarkctl node label <节点> rlark.io/container-node=true` 补上），所以金山云能装（开发机 `ksyun-dev-1` 是容器节点，不放公钥，也不进 ssh-config）。等不及发布时 `rlarkctl addon install` 用同样的取值装（Gateway 的 Addon 目录要有 v0.1.1：按这个提交的 Gateway，或把 `catalog/node-ssh-keys` 放进管理机的 `addons/node-ssh-keys-v0.1.1`；网关要有把 `robot-ssh-keys` 发到每个集群的这一版）。装上后 Pod 日志一行 `<账户>: N people's keys`，`rlarkctl robot ssh-config` 列出这些节点。金山云手装 v0.1.1 以后，不要再 apply `ci-ec56f36-c3cba1d` 和更早的发布：它们把 node-ssh-keys 记为 v0.1.0，会把金山云换回没有容器节点避让的版本，DaemonSet 落到 `ksyun-dev-1` 上起不来；下一份整套发布要从包含这个提交的树出。

## 提高文档级别的改动（分两次 apply）

阶段 `controller` 的门 `gateways-understand: N` 在 `station-agents`（换网关）之前：新级别的 controller 要等所有网关先认得新文档。所以给文档加字段的提交（`documentLevel` 加一）分两次上线，两次用同一个提交（同一棵树、同一个 `rlarkctl`）：

1. 只换 `station-wireguard`（快速上线 `--image station-wireguard=…`），`station-controller` 沿用上一个发布：`controller` 阶段没有变化，门不查；`station-agents` 按树换掉各集群的 Station DaemonSet，网关报到新级别。
2. 所有有文档的成员的网关都报到新级别后（NetworkEnrollment 的 `status.observation.gateway.documentLevel`；离线的节点上线后会换），从第一次的发布再生成一个只多 `--image station-controller=…` 的发布，照常 `apply`。

一次带上两个镜像的发布会停在 `controller` 的门前，不改任何东西。

## 先 tuner 后网关的改动（分两次 apply）

网关只向 `link.json` 旁 `restart-owner` 写了组件名的机器请求重启，这个文件由 `s1u-robot` 的 tuner 写。阶段顺序是 `station-agents`（换网关）在 `addons`（换 tuner）之前，一次上线两个镜像时，中间这段时间里机器人断网 3 分钟以上只记 `unowned`、不重启。所以引入 `restart-owner` 的提交分两次上线，两次用同一个提交：

1. 只换 `s1u-robot`（快速上线 `--image s1u-robot=…`），`station-wireguard` 沿用上一个发布：旧网关照旧向每台机器人请求重启，新 tuner 照旧执行并写上 `restart-owner`。这段时间机器人的链路记录不到 RLark（新 tuner 不再自己写 `rlark.io/link`），只少了可观测性。
2. 每台机器人主机上都有了 `/var/lib/station/wg/restart-owner`（离线的上线后会写）后，从第一次的发布再生成一个只多 `--image station-wireguard=…` 的发布，照常 `apply`。

## 发布删掉的手装对象

`release.RetiredNamespaces`（`apps/rlark/astribot/release/site.go`）是站点曾在 Station 旁边手装、现在由 Station 自己做的东西所在的命名空间。带树的运行在 `station-agents` 阶段、换 Station DaemonSet 之前从每个成员集群删掉它们（计划里一行 `<集群> namespace <名字>: present -> (none)`；`--back` 不删也不恢复）；发布账号只对这几个名字有 `delete`（`astribot/release/member-rbac.yaml`）。不手工 `kubectl delete`。

- `rlark-station-system`：办公室集群里的 `rlark-station-nas-forwarder`（station-forwarder，`imagePullPolicy: Never` 的手装镜像，只放 `10.254.240.4` 到 NAS 的 445）。删掉 Pod 不动它装的 iptables 规则（它从不删自己的规则），所以在新的转发生效前 196 照常能挂 NAS；声明了 `forward` 之后，cailiang 的网关删掉这些带注释 `rlark-station-forwarder-v1` 的规则。机器上的 `/var/lib/rlark-station-forwarder/` 和容器运行时里的镜像 `docker.io/library/rlark-station-forwarder` 不再有人用，留着无害，节点重装时没了。

## 上线

在管理机上，以 root，在 `astribot/release/` 下：

```bash
rlarkctl release apply -e environments/live.yaml -r releases/<名字>.yaml --tree <rlark.tar> --dry-run
rlarkctl release apply -e environments/live.yaml -r releases/<名字>.yaml --tree <rlark.tar>
```

- `--dry-run` 只打印每个阶段会改什么。
- `rlarkctl`、`environments/live.yaml` 和 `releases/` 取自含 a4e1f7a 的提交（`git merge-base --is-ancestor a4e1f7a <提交>`；历史压缩后看 `manifest.go` 有没有 `gatewayPrograms`），通常是分支最新的；只有 `--tree` 是发布那个提交的树。更早的 `rlarkctl` 严格读取 `live.yaml`，不认 `station.gatewayPrograms` 就报错；更早的 `live.yaml` 没有这一项，会把有自己网关镜像的集群换回发布的 `station-wireguard`。发布的提交比 a4e1f7a 早时，不要用那棵树里的 `rlarkctl` 和 `live.yaml`。
- 不带 `-r` 用 `live.yaml` 的 `release:`。`--tree` 是发布那个提交的 `git archive`（CRD、RBAC、清单从这里取）。`--timeout` 是每阶段的等待（默认 10 分钟，乘 `timeoutFactor`）。
- 运行前把现状记在 `/home/server/rl/management/release/runs/<时间>-before.json`，日志在同目录 `<时间>-<发布>.log`。同时只有一个运行（kcp 里的 Lease）。
- 管理员 delist 过的集群（`rlarkctl cluster delist`，机器已交还、登记还留着，如百度）运行不碰它，计划和最后一行 `every stage done` 都会列出它；`restore` 后的第一次运行再把它带到发布。只是心跳断了的 `Offline` 集群照常连，连不上就停下：它可能正是这次发布换坏的。
- 每个阶段改完就读回并跑检查，直到成立或超时；一个阶段不成立就停下，打印回退命令。原地再执行同一条命令会从停下处接着做（已经符合的阶段跳过）。
- 成功后写发布记录 `rlark-system/rlark-release-current`。
- 上线后提交 `releases/<名字>.yaml`，并把 `live.yaml` 的 `release:` 指向它。

### 13 个阶段

| 阶段 | 改什么 | 检查 |
|---|---|---|
| `images` | 发布里站点仓库缺的镜像和安装器底座，从金山云仓库按摘要拷进来；不拷安装包（`installer-live`，Station API 发的是文件）和写成别的仓库名字（`localhost:5555/…`）的镜像 | 逐个读回 |
| `prewarm` | 控制面的镜像预先拉到管理机 | `nodes-unpressured` |
| `crds-rbac` | `rlinf.io`、`station.rlark.io` 的 CRD；RLark 组件（含集群升级所需的 Gateway 和 Controller Manager 角色）和 Station 的管理面 RBAC；各成员集群的 Station RBAC | — |
| `gateway` | 控制面 gateway 容器（和 compose、env 文件） | `clusters-online`、`addons-ready` |
| `station-api` | 安装器放进 `station.bootstrapDir`，再换 station-api 容器；读回 Station API 就绪、发的安装器是这一份 | `enrollments-enrolled`、`observations-fresh` |
| `controller` | station-controller 容器（先等所有网关认得新文档级别）；读回它就绪 | `documents-unchanged`、`enrollments-enrolled`、`network-connected` |
| `cluster-agents` | 每个集群的 agent，一个集群一个集群来；镜像之外还写定它的形状：内存上限 4Gi（请求 256Mi），超了由 kubelet 重启 agent，不再吃掉节点上 Run 的内存；指标和 pprof 只开在节点的 `127.0.0.1:10381`（agent 用宿主机网络） | `clusters-online`、`addons-ready`、`nodes-ready`、`nodes-unpressured` |
| `node-agents` | 每个集群的节点 agent（Cluster `spec.nodeAgents.image`） | `clusters-online`、`nodes-ready`、`nodes-unpressured` |
| `station-agents` | 各成员集群已有的 Station DaemonSet 改成这棵树的 `station-agent.yaml` 写的样子（整个 `spec`，selector 除外），镜像和拉取账号在同一次写入里换成发布的，模板和它启动的二进制始终出自同一个提交。计划里逐个字段列出差异（和集群 API server 对这份清单 dry-run 的结果比，补的默认值不算差异）。DaemonSet 是 OnDelete，由集群 agent 按 `rlark.io/rollout` 换 Pod，这个阶段等它们换完。不带树的运行（`--back`、`--to`）只改镜像和拉取账号，模板其余部分不退回 | `observations-fresh`、`enrollments-enrolled`、`links-connected`、`documents-unchanged`、`network-connected`、`nodes-unpressured` |
| `server` | rlark-server、rlark-controller-manager 容器 | `clusters-online`、`nodes-ready` |
| `console` | rlark-ui 容器 | — |
| `addons` | 版本或取值和发布不同的 Addon，按 `after` 顺序 | `clusters-online`、`nodes-ready` |

- 一个阶段只允许它声明的 Pod（`recreates`）被重建；旁边有别的 Pod 新起，阶段会保守地停下。看清是无关的 Pod 后，再执行同一条命令。
- 换控制面的一个服务时，依赖它的服务也会重启（控制台的 nginx 记着 gateway 容器的地址）。
- 发布带的 Addon 跟着发布走；机器人上发布之外的取值（`powerOff`、`reboot` 等）保持站点设的。

只改 agent 的形状（不换任何镜像）时，不必生成发布：`rlarkctl release state -e environments/live.yaml > <文件>` 读出现网，再 `rlarkctl release apply -e environments/live.yaml --to <文件>`。期望就是现网本身，计划里只有各集群的 `agent shape`，发布之外的热部署都不动。

看集群 agent 的内存：在它所在的节点上 `curl -s 127.0.0.1:10381/debug/pprof/heap > heap.pb.gz`，`go tool pprof -top heap.pb.gz`；隔几小时各取一份，`go tool pprof -top -diff_base=<早的> <晚的>` 看涨的是什么。

## 上线后看什么

- 日志最后一行 `release <名字>: every stage done`。
- 控制面：`docker ps` 看当前发布服务的镜像；MediaMTX 仅在显式启用 `camera-media` profile 后运行。
- 各集群：`rlarkctl release kubectl -e environments/live.yaml --cluster <集群> -- get pods -A`，看 `rlark-system`、`station-system` 没有异常 Pod；节点都 Ready。这条命令用每个集群里的只读账号 `rlark-system/rlark-reader`（看得到工作负载、日志、事件，读不了 Secret），机器上不留管理员 kubeconfig。
- 机器人：`s1u-robot` Pod 全就绪，`rlark.io/power-state`、`rlark.io/self-check-state` 正常。

## 发布之外的现网改动

上线可以不走 `release apply`（最快的方式）。这样改的现网就和 `rlark-release-current`、`live.yaml` 记的发布不一样，下一次从上一个发布文件生成新发布时要把这些取值带上，否则会被改回去。

`ci-d6b8040-96879ca` 是 2026-12-01 19:30 的现网（从现网读回来写的，没有构建，也没有 `apply`）：下面到那时为止的改动都在里面，从它往后生成新发布。

- 管理面 gateway、controller-manager、station-api、station-controller、`astribot-iam`、控制台的镜像只在 `localhost:5555`，发布文件就按那个名字写。`installer-live`（0734b025）两个仓库都没有，只有 `station-bootstrap` 下的文件和 KS3 的一份；`images` 阶段不再往站点仓库拷安装包（Station API 发的是文件，文件不在时才从 `registry.source` 取）。重装管理机前先把这些推进仓库。
- `station-wireguard` 各集群不同：发布是 18e24f08（全部 `station-agent-network`，以及金山云、百度、深圳的 `station-agent-host`）；`rlark-robot-s1u-01`、`rlark-dongguan-dev` 的 `gateway-program` 是 7a550939、ddc15b58，写在 `live.yaml` 的 `station.gatewayPrograms`。发布带更新的 `station-wireguard` 时删掉这两行，否则这两个集群的网关不跟着换。
- `rdma-device-plugin` 各集群不同（百度 v0.3.0、金山云 v0.1.0），不在这个发布里，`apply` 不碰它；但 `pinned.yaml` 有它，`release candidate` 生成的下一个发布会把金山云从 v0.1.0 升到树里的版本。不想升就从生成的发布文件里删掉这一项。
- `site-registry` 的 `prewarm` 只对 `role: cache` 起作用，现网没有。发布仍要写它：Gateway 新建集群的站点缓存从发布记录取这个值，没有就不预热。下一次 `apply` 会把装了 `site-registry` 的集群的这个取值对到发布（包括金山云上的旧值），不是 cache 的清单不变。
- 管理机的 `~/rl/management/bin/rlarkctl` 和 `~/rl/RLark` 是 11-30 的：它还要 `station.cluster`，对现在的 `live.yaml` 报它为空，也不认 `gatewayPrograms`。上线不用这两份，`rlarkctl`、`live.yaml` 和 `--tree` 从哪个提交取见“上线”。
- 分支历史压缩后，`source.rlark` 要改成内容相同的新提交，`apply` 才认 `--tree`。

- 2026-11-27 20:31：Fleet dd5e62b 的机器人镜像 `fleet/robot@sha256:9f948f819969b4a09b7593260f4a94f896a88e1b1391641c145940543488cbc7`（底座 f3c2e900 未变）经 Gateway `PUT /api/v1/clusters/<集群>/addons/<名字>` 只换两处：`rlark-robot-s1u-01/s1u-robot` 的 `deviceImage`、`rlark-local-dev-gpu/fleet-episode-relay` 的 `image`（都从 `cb6d0171…` 换来），Addon 版本不变（v1.7.4、v0.1.0）。没走发布：dry-run 会把控制面 gateway、rlark-ui、astribot-iam 换回发布里的镜像，而它们跑着 liangcai 当天 20:08 的热部署。两集群 site-registry 的 `prewarm` 仍列旧摘要。按这次的现网生成的发布文件在管理机 `/var/lib/rlark/release/builds/ci-13b2594-dd5e62b/rlark/astribot/release/releases/ci-13b2594-dd5e62b.yaml`（没 apply，所以不进 `releases/`）。
- 同一晚同样只经 Gateway 换 `rlark-robot-s1u-01/s1u-robot` 的 `deviceImage`（底座 f3c2e900 未变，`fleet-episode-relay` 仍是 9f948f81）：21:17 Fleet 2a21d7c `fleet/robot@sha256:7f82d7ddfa0b…`（generation 46）；21:22 Fleet b20be42 `fleet/robot@sha256:f3e2de290170182ff6a4c2b2ec623482d37fdd20b8632024198f9cdde1ba2412`（47）；22:5x Fleet b7a3965 `fleet/robot@sha256:3286630ca30088ff1dde73713dd7ea77dfb8bb534703dda4822965c3129d92d6`（48，记录文件由单独线程分批 fsync）。都在没有 Run、机器人没人占用时换。
- 2026-11-28 00:0x：控制台 `rlark-ui` 换成按 061c9faf 构建的 `localhost:5555/rlark-ui:portal-061c9faf`（`sha256:3127a3b5fcf36214ad3085a2249d0895a69306eec3f2810a28453aea3a356910`，在管理机上用 `rlark-ui.Dockerfile` 构建，底座同 `images` 里的两个 mirror 摘要）。原因：liangcai 11-27 21:45 热部署的控制台（f8f2503，页面目录 bind 挂载进容器）构建时漏了 `VITE_IAM_PORTAL=1`，门户守卫没开，带会话打开 `/`、`/admin` 出现 RLark 原生登录页；061c9faf 起生产构建一律走门户。只改了 `/var/lib/rlark/rlark.compose.yaml` 里 `rlark-ui` 的 `image` 后 `docker compose -p rlark … up -d --no-deps rlark-ui`（备份 `rlark.compose.yaml.bak-20261128-console-portal`），不再挂页面目录；gateway、astribot-iam 仍是 liangcai 的热部署。回退：把 `image` 改回 `localhost:5555/rlark-ui:scheme-b-20261127-124706` 再 `up`（那会是不带 bind 挂载的 12:49 版本页面，不是 21:45 的）。
- 2026-11-27 22:53 / 23:50：断网自愈（`feat/node-netheal`，并入 `astribot/main` 的提交见 git log）叠在现网镜像上只换一个文件构建：`rlark/station-wireguard@sha256:d9f3c55a988f8b77ca7eed18ba32e163389b62e3d1ab3b521690285288dc9ce9`（`FROM` 现网 `682eaf02…`，换 `/station-gateway`），`rlark/s1u-robot@sha256:ee1298ad22bf25050c5d3b0a094c5e9a9d7827b0a1c2e895619804d1e74d2def`（`FROM` 现网 `9bbf6913…`，换 `/s1u/tuner/node_tuner.py`）。`rlark-robot-s1u-01` 上：`station-system/station-agent-host` 的 `gateway-program` 镜像用 `kubectl set image` 换（generation 30；`station-agent-network` 和其他集群没换）；`s1u-robot` 的 `image` 经 Gateway PUT 换（generation 49，`deviceImage` 仍是 Fleet b7a3965 的 `3286630c…`）。两个摘要都只在办公室仓库，没拷金山云。下一次发布要带上这两个镜像，或者整套构建（构建出来的同一份代码）。
- 2026-11-28 12:1x：`rlark-robot-s1u-01/s1u-robot` 的 `deviceImage` 经 Gateway PUT 换成 Fleet 63b8889a 的 `fleet/robot@sha256:ae72deaf6e4edc1f01ddab33a50cf4efee80bec5d37d932567441d27c7a3f129`（新底座 `fleet/robot@sha256:75d91a7497d384f7da6835f68d70b3bb9581db6078ac052e3061b301521aa21a`，SDK d947830；generation 51）。
- 2026-11-30 13:0x：Fleet cc00059a 的 `fleet/robot@sha256:6912121d4de031b8a10a611a8f6e17bae05cb7a13de77e9b462b5e3a6fb2875a`（底座 75d91a74 未变，管理机 `/var/lib/rlark/release/builds/fleet-robot-cc00059` 构建，只在办公室仓库）经 Gateway PUT 换两处：`rlark-robot-s1u-01/s1u-robot` 的 `deviceImage`（generation 54，版本 v1.7.5、`image` 都不变）和 `rlark-local-dev-gpu/fleet-episode-relay` 的 `image`（generation 4，从 `9f948f81…` 换来，v0.1.0 不变）。换时没有 Run、没有机器人被占用。
- 2026-11-30 14:0x：Fleet a515f578 的 `fleet/robot@sha256:efbb1a2c011d3081c4ffc44797ccd1e39171bf2401e4db7de35805343b8c2f97`（新底座 `fleet/robot@sha256:dbee36c0fb3d98158d77f40e763c1d92fdc95b8637ade61d24b47e08f3c59bd7`，SDK d2df88e；管理机 `/var/lib/rlark/release/builds/fleet-robot-a515f57`，只在办公室仓库）经 Gateway PUT 换 `rlark-robot-s1u-01/s1u-robot` 的 `deviceImage`（generation 55）和 `rlark-local-dev-gpu/fleet-episode-relay` 的 `image`（generation 5），Addon 版本不变。换时没有 Run 占用机器人。
- 2026-12-01 00:5x–01:2x：只换 Gateway，现在是 `localhost:5555/rlark@sha256:8c615e5bd63563c569027c11f2d37ac904f8a7538c6abdc09cf7f5e823d690a3`（e9346a0 的 gateway 叠在 f657c70a 上，原环境文件 `control-plane.env.bak-gateway-f657c70a`）。目录 `addons/nvidia-gpu-v0.1.0` 给发布记录里的旧版本用；`rlark-dongguan-dev`、`rlark-baidu-5090` 的 `nvidia-gpu` 是 v0.1.2，发布记录仍是 v0.1.0。安装包（a614c352…）还没带上 e9346a0 的 `lib.sh` 改动（不导入宿主 containerd 的 drop-in），v0.1.2 插件已在节点上补上。
- 2026-12-01 08:1x：只换控制台，`localhost:5555/rlark-ui@sha256:51bb4bbfc2ddd2ca72a7826e1e922145f367c40dc8605590b7fa752f08b8aa59`（d1fe467 的 dist 叠在 b0f48c73 上；原环境文件 `control-plane.env.bak-ui-b0f48c73`）。
- 2026-12-01 09:03：只换 Gateway，`localhost:5555/rlark@sha256:cf5d1168e3ec1689578533a8d2c0d3326a524dba96ab29fd7bcb97ff436044f6`（5584fe3 的 gateway 叠在 8c615e5b 上；原环境文件 `control-plane.env.bak-gateway-8c615e5b`）：新建集群和 SSH 入网给节点写 `rlark.io/gpu-model`。
- 2026-12-01 11:5x：`machines`、`nodeclasses` CRD（`naming.bodySerial`、`naming.displayName`、`status.bodySerial`）；Gateway `localhost:5555/rlark@sha256:728ba38eba94f26980046643932414fcc33a385c092c4f88648629fd49027463`（e601d55 叠在 cf5d1168 上）、station-controller `localhost:5555/station-controller@sha256:b8542ed25451748ae0504465fc48457d6e3828db17519d3109dd2094efdc19b2`（efd2be3 叠在 d55e5158 上）、控制台 `localhost:5555/rlark-ui@sha256:fe04ac53b836abfea027b35ccf17a27deb2e704cfa21a44f7c7a07fd403f88cb`（950b745 的 dist 叠在 ecd537d0 上）。原环境文件 `control-plane.env.bak-sn-cf5d1168`。NodeClass `s1u` 的 naming 经接口改成 `s1u-%03d`、`S1U-%03d`、`s1u_%03d`，本体 SN 读 `/etc/astribot_config/robot_param.yaml` 的 `serial_number`。
- 2026-12-01 12:5x–13:1x：机器人入网默认归厂商。`machines`、`nodeoperations` CRD（`holder`），management-rbac（station-controller 建 Node、写 nodes/status 和心跳 Lease）；Gateway `rlark@7a5f67af747b…`、controller-manager `rlark@341fdad1091d…`（叠在 ff26a9fb 上）、station-controller `station-controller@31b5c36448ed…`、控制台 `rlark-ui@592df61c387e…`（都在 localhost:5555，摘要全文在 `control-plane.env`），安装包 `staging-artifact@sha256:f0c9ec2975d1…`（上一份换了脚本和 station-bootstrap，station-gateway 和镜像不变），station-api 只换安装包。原环境文件 `control-plane.env.bak-held-728ba38e`。
- 2026-12-01 13:4x：只换控制台，`localhost:5555/rlark-ui@sha256:0600f267798f481b3c153fee52cc9b0d4efb6c9424f1554c5704d78001ce7c43`（63eb920 的 dist 叠在 3be86aad 上，JS 内容与 3be86aad 相同，只有样式不同；原环境文件 `control-plane.env.bak-ui-3be86aad`）。
- 2026-12-01 13:3x–13:5x：归厂商的机器人写同一份 NetworkEnrollment。management-rbac（station-controller 可建 networkenrollments）、`networkenrollments` CRD（只改说明）；Gateway `rlark@58edb7a05e05…`、station-controller `station-controller@a7eeec1d4ee9…`、控制台 `rlark-ui@d377b805fd66…`（含 63eb920；中间的 7fef4f09 约几分钟盖掉过 63eb920 的样式）。原环境文件 `control-plane.env.bak-views-7a5f67af`。
- 2026-12-01 14:2x：接管和归还的滑块（ba30720）。`nodeoperations` CRD（Action `Return`）；Gateway `rlark@edc8a0916006…`、IAM `rlark@ab890b7a6edc…`、station-controller `station-controller@2914190de3a1…`（连同插件目录）、控制台 `rlark-ui@d35bdacf5c3a…`、安装包 `staging-artifact@sha256:606379d19ddeb…`（station-bootstrap 的时钟上限 4 分钟）；`rlark-robot-s1u-01` 的 `s1u-robot` 升到 v1.7.6（只多 `bootstrap/handover/`，镜像不变）。原环境文件 `control-plane.env.bak-holder-58edb7a0`。没有在真机上切换过。
- 2026-12-01 14:0x：接管时先关驱动、下电（`idle.sh`，`s1u-robot` v1.7.7），批量接管/归还进节点列表和场站节点（87daf95）。Gateway `rlark@4cfd627f3b6f…`、station-controller `station-controller@2d76598cb8b6…`、控制台 `rlark-ui@38ad0ebad9b0…`（含 a2a407e；中间约几分钟是没并入它的 5c879002）。原环境文件 `control-plane.env.bak-batch-edc8a091`。第一次真机接管：S1U-314，14:10–14:25 成功（安装包 1.9 GB 最低优先级传 3.5 min，整机重启 3 min）。
- 2026-12-01 14:0x：厂商页面改从控制台开（5141 端口）。控制台 `rlark-ui@sha256:0200a801444cfb49a43b1d15d4f162b478250376f55fb9c6a8150285c41a9399`（叠在 d35bdacf 上，含 ba30720）、`astribot-iam` `rlark@sha256:cc3c0c97a0a33cfd8c5997c7d924b2e84fc9b11eb1cfe1355e35fed8188f34bf`（叠在 ab890b7a 上，operator 可开厂商页面），compose 的 rlark-ui 加 `5141:5141`。原文件 `control-plane.env.bak-vendor-page-d35bdacf`、`rlark.compose.yaml.bak-vendor-page`。下一个换控制台的要带上 `rlark-ui.nginx.conf` 的这一段，否则厂商页面入口会没有。
- 2026-12-01 14:4x：只换控制台，`localhost:5555/rlark-ui@sha256:3e0d49794b9158325227fc2b29f01dff0b7c4f34795810d6cfdb5b95aefcd434`（机器人卡片的状态和控制排成一行；dist 叠在 38ad0eba 上，nginx 配置不变；原环境文件 `control-plane.env.bak-ui-38ad0eba`）。
- 2026-12-01 14:5x：只换控制台，`localhost:5555/rlark-ui@sha256:3bb7b717fea1100521e1b69481f6fb7466e5a4829bfb52f93bca7f80f18bf869`（场站节点的统计、筛选、选择和分页排成两行；dist 叠在 6fe9e72a 上，nginx 配置不变；原环境文件 `control-plane.env.bak-ui-6fe9e72a`）。
- 2026-12-01 15:0x：厂商页面的相机。Gateway `localhost:5555/rlark@sha256:77bf215073ddd8cf706e0c4f82f774b1aa7805120574a3ee66a183c5dfa7118d`（8700224 的 gateway 叠在 4cfd627f 上），控制台 `localhost:5555/rlark-ui@sha256:6fe9e72a7457e079dd71ca4377f6db89c483b455156ef589e8a10909badb0f0e`（只换 nginx 配置，叠在 3e0d4979 上）。原环境文件 `control-plane.env.bak-vendor-camera`。
- 2026-12-01 15:0x：接管和归还不重启、不动电源和驱动（a405301）。Gateway `localhost:5555/rlark@sha256:b08b168cdada2cc9239f52f85631bce29047f6bc65d03863ec5e58f020dfc57f`（叠在 77bf2150 上）、station-controller `localhost:5555/station-controller@sha256:8ec29fcac4935159fb27d68438278367268756afb67ae9dd68f534917e88e721`（连同插件目录，叠在 2d76598c 上）、控制台 `localhost:5555/rlark-ui@sha256:590dea52d66340d6bb57b58f54b76a375ca75f41ec48a22b8c97e28c5be47b4b`（叠在 3bb7b717 上）；`rlark-robot-s1u-01` 的 `s1u-robot` v1.8.0，镜像 `rlark/s1u-robot@sha256:c379e2f930cb52c573fa306823bfb25be47947d43f20f606047786831f5bc5a1`（tuner 叠在 c6233909 上），`reboot=never`。原环境文件 `control-plane.env.bak-fast-77bf2150`。之后 station-controller 换到 `localhost:5555/station-controller@sha256:6664a3353dd703dba622242b3d3e841fccecce8b166bde1d27f6ebfc0f9e9801`（fe0bee2：首次接管多一步 `Settle`，归还按所有 cgroup 层级停容器）；插件参数没动，v1.8.1 只有脚本不同，没有 PUT。真机：314、114 首次接管各 6 min 和 9 min；之后接管 4.9、5.8、6.5 s，归还 4.6、6.6 s，驱动一直在跑。归还后的官方遥操作没验证。
- 2026-12-01 15:4x：时钟（bbec401）。Gateway `localhost:5555/rlark@sha256:297ba821499fa67a3b7b82d5382bde1a17ffd3e6f4f9ccd55880ccaa229649b4`（叠在 b08b168c 上）、station-controller `localhost:5555/station-controller@sha256:2bb9f3c4d664841777c6970b0d5122372e0cbc2e7d719c010c66d645fbfbe806`（叠在 2d76598c 上）、`s1u-robot` v1.8.3 镜像 `rlark/s1u-robot@sha256:b184381aff62102861719903a195f48d9bc4f2cbfb8a3275c0a9954614e8685d`（tuner、clock 叠在 c6233909 上）。
- 2026-12-01 15:5x：所有节点的时钟由 station-controller 集中测（55bda1c）。`networkenrollments`、`sitenetworks` CRD（`clock`，用 `runtime/identity/rlark-release/kubeconfig` 应用）；station-controller `localhost:5555/station-controller@sha256:b4145b402553da6d71eebb243d232853048b4b61caae71a88a01bc8f3b033ab3`（叠在 2bb9f3c4 上）、Gateway `localhost:5555/rlark@sha256:77cc7e9ec4baa13a5014260c147f8acaf2d2d2a79f1aea37dcde05000d2f5917`（叠在 297ba821 上）、控制台 `localhost:5555/rlark-ui@sha256:20075c1305127be1ee8625a4a333820e3901e06b00f7ec12451419a00b49c9cf`（叠在 590dea52 上）。原环境文件 `control-plane.env.bak-node-clock`。
- 2026-12-01 16:0x：station-gateway 持续校时（5ffc191）。`rlark/station-wireguard@sha256:7a55093906c456d2d6a9ab7c70d8fbb2d6762dbff73662dabc3804e455d6b126`（叠在 18e24f08 上，只在办公室仓库），`rlark-robot-s1u-01/station-system/station-agent-host` 的 `gateway-program` 用 `kubectl set image` 换（从 generation 32）；server008 已换上。归厂商的机器人没有 station-agent-host，下一次接管时才换。其它集群没换。
- 2026-12-01 16:3x–16:4x：公网入网码（b4be6ad 起）。`nodeadmissions`、`clusterprovisions` CRD，management-rbac（命名空间 `station-control-planes` 和 station-api 在里面写 Secret），compose 加 `--installer-storage`（`INSTALLER_STORAGE=ks3:ks3-regular/post_train/rlark/installer`）；Gateway `localhost:5555/rlark@sha256:62ead112b3519135424cc998d3d37a9b85af163e3fe5ef6361e261d58c1f2aeb`（叠在 c4e57256 上）、station-api `rlark@sha256:27f3caf3180cf4ecb887e7783357e8ed3b60a1c1cd33200c58814b979df7abed`（叠在 1a69f703 上）、station-controller `station-controller@sha256:f7add4d961049b273d042dc40b7064bdb4c9c023f45bbd4b33461772a88d1788`（叠在 1bb6256e 上，随后由 e228b79 的换掉）、控制台 `rlark-ui@sha256:299331a746186d7ead037315d8ac25d7f8563d60e33a621bd8456094d8f097c1`（fd1bc28）、安装包 `staging-artifact@sha256:0734b02589be7f273d8630e22d18699b5aed5162e7be92ef8e43a16ee44d6792`（606379d1 换 station-bootstrap 和 station-gateway）。SiteNetwork generation 42：`instance-1i6vb6ic-1` `relay: true`，所有节点的隧道文档没变。原文件 `rlark.compose.yaml.bak-public-join`、`control-plane.env.bak-public-join`（和 `-join2`、`-join3`）、`legacy/sitenetwork-before-public-join-20261201.json`。
- 2026-12-01 16:1x–16:3x：接管结束官方遥操作、归还再启动（fec7b39、bcdfe83）。Gateway `localhost:5555/rlark@sha256:c4e572562a616af8a2067d207b8f5305d77c1ed7b7540db8e4a9cfe19aa493f7`（叠在 77cc7e9e 上）、控制台 `localhost:5555/rlark-ui@sha256:634ff2178ae58654bc4d0be25eda07e6341c4476e059e39c4cb3ac8d780a38dc`（叠在 20075c13 上）、station-controller `localhost:5555/station-controller@sha256:1fb64d7d2c1be0e7e18ece912968a0ebac0d6ce01c173df0b1bc86414902cce6`（叠在 f7add4d9 上）；`s1u-robot` 插件参数没变（v1.8.3），v1.8.5 只多 `handover/` 的脚本，没有 PUT。六台都测过：接管 4.9–8.7 s，归还 5.0–6.6 s，驱动一直在跑。
- 2026-12-01 16:47：时钟期望分局域网 5 ms、其它 50 ms（e228b79）。`sitenetworks` CRD（`clock.localMaxOffsetMilliseconds`），station-controller `localhost:5555/station-controller@sha256:cf870089376083d84b15c9080043b1f7252902adb9c3a9fbf0b9dd1bada7031f`（6d4ec0b 叠在 1fb64d7d 上）。原环境文件 `control-plane.env.bak-clock-local`。
- 2026-12-01 16:2x：只换 controller-manager，`localhost:5555/rlark@sha256:554d6a58245025b06b01f8f2cc93f38f461cd83bab783e253b7dda1a8e3d6e67`（7cb9edc 的 controller-manager 叠在 341fdad1 上；原环境文件 `control-plane.env.bak-cm-341fdad1`）：多实例 GPU 的 Job 自动用集群的 RDMA。kcp 里 ClusterRole `rlark-controller-manager` 加 `addons` 只读（e307aa9 的 `components.go`，先用发布身份补的）。`rdma-device-plugin` 在 `rlark-ksyun-gpu`、`rlark-baidu-5090` 上加了取值 `environment`（NCCL 变量），版本仍是 v0.1.0；Gateway 的目录还没有 v0.2.0 的这个参数，下次换 Gateway 时带上。
- 2026-12-01 16:5x：只换控制台，`localhost:5555/rlark-ui@sha256:126434139ce6bb20930543f3186ffc888f51f3b66c1208f429cfb312c10bc96c`（c6e48c1 的 dist 叠在 299331a7 上；原环境文件 `control-plane.env.bak-confirm`）：接管、归还的确认改成页面内的框。
- 2026-12-01 17:12：只换 controller-manager，`localhost:5555/rlark@sha256:b768d146a80903b50cfb3e37c83131db1de8d2432edade954d48cb42deb24db6`（b71e036 的 controller-manager 叠在 554d6a58 上；原环境文件 `control-plane.env.bak-cm-554d6a58`）：已有的 Task 留在所在集群，不再按剩余设备重新放置。换的时候现网没有占满 GPU 的 Job，没在真 Job 上看过。
- 2026-12-01 17:14–17:16：Fleet 96879ca8 的 `fleet/robot@sha256:415256be60b45ce212a003be71513924067be6dcb5207f543fe27f6a53a722ed`（底座 dbee36c0 未变，在管理机上构建，只在站点仓库）换 `rlark-robot-s1u-01/s1u-robot` 的 `deviceImage`（generation 60 起，版本 v1.8.3、`image` 不变）和 `fleet-episode-relay` 的 `image`（从 `efbb1a2c…` 换来，v0.1.0 不变）。用发布身份 `kubectl replace` 只改这一个值：控制台“配置”保存会把版本一起带到目录里的版本（当时 v1.8.4）。换时没有 Run、没有机器人被占用。
- 2026-12-01 17:3x：`rlark-baidu-5090` 的 `rdma-device-plugin` 升到 v0.3.0，取值 `peers`=`192.168.32.2 192.168.32.3`（节点间 RoCE 会话保活）；Addon 目录 `addons/rdma-device-plugin-v0.3.0` 在管理机上（内容同 c569bf2），没有换 Gateway。`rlark-ksyun-gpu` 仍是 v0.1.0。
- 2026-12-01 17:5x：只换控制台，`localhost:5555/rlark-ui@sha256:76735d88512e591e6150b55454e4e9f3d974127d3eac60b5617786f7539e2220`（任务列表的“运行中”“GPU 任务”快捷筛选；dist 叠在 12643413 上，nginx 配置不变；原环境文件 `control-plane.env.bak-ui-12643413`）。
- 2026-12-01 17:36–17:47：电源、驱动、相机、整机重启按事件动手（04b4dbe、5273d7f）。Gateway `localhost:5555/rlark@sha256:a61a0340524b29d6c346254f2dbb2c5a1bd08d8cad645498c0b2253d7168cc0f`（叠在 62ead112 上，多 `station/node-events`）、控制台 `localhost:5555/rlark-ui@sha256:e77b76c5b748a8351b32118472b73037afa80877659fa9bda7a527d382c8ea26`（叠在 76735d88 上）；`rlark-robot-s1u-01` 的 `s1u-robot` v1.8.6，镜像 `rlark/s1u-robot@sha256:f1cf3ec89f2eb7cd9a65709ef471691a2152b36c6dab6ed9e13784042c50b7d2`（叠在 c6233909 上），`deviceImage` 不变。原环境文件 `control-plane.env.bak-ms`，原插件 v1.8.3、镜像 b184381a。S1U-336 实测：下电 17.3 → 7.1 s（含 5 s 落臂），上电启动 19.1 → 10.0 s（厂商上电 7.3 s、启动 2.6 s），驱动退出到发出启动 0.13 s，相机驱动没了到发出启动 0.8 s、8 s 后有画面，整机重启 0.9 s 停驱动、14 s 断线、3 min 27 s 回到就绪（5273d7f 去掉其中开机后白等的 29 s，没有再重启实测）。
- 2026-12-01 17:5x：场站页机器人位置固定（按名称，离线、归厂商都占位）、画面不再变白、多台一起按住回位、节点推送不含心跳（5268876 起）。Gateway `localhost:5555/rlark@sha256:ab6206ffbce31880fb19d9fe8b2ad6686b5a46c76aee1e922da141e0d4bd0ed3`（叠在 a61a0340 上）；控制台叠在 e77b76c5 上，两次，第二次（每页 24、归还时名字不闪）的摘要见现网环境文件。原环境文件 `control-plane.env.bak-places`。
- 2026-12-01 19:0x：只换 Gateway，`localhost:5555/rlark@sha256:3ec850a930e9ae7a6afb4c610cc07cdd59821afb97681d1e1d68594a8c50efe1`（2f2bed7 的 gateway 叠在 ab6206ff 上；原环境文件 `control-plane.env.bak-gateway-ab6206ff`）：新建集群装最新版的 Addon，不再受发布记录里旧版本限制。
- 2026-12-01 18:46：station-gateway 的授时间隔（97c62e3）。`rlark/station-wireguard@sha256:ddc15b588cb5a5ca165cbad226ea785823fba2840f371e65bcfd83efb3a8f839`（叠在 18e24f08 上，站点仓库和金山云仓库都有）换 `rlark-dongguan-dev/station-system/station-agent-host` 的 `gateway-program`（cailiang、alexfu）。`rlark-robot-s1u-01` 仍是 7a550939（机器人和 server008 不经授时服务，行为相同）。
- 2026-12-02 20:48–20:56：修复流水线控制台/网关/station-api 上线（0947e4f，替换 cailiang 的旧 hotfix 控制台 eb906075）与 `lab` 站点 `leavesLocalOnly` 经 `server008` 中继（6bcc404）。控制台 `localhost:5555/rlark-ui@sha256:25521cccfee390314db92ac326dd772db9cb365f42075bc6fa7507c572701841`（0947e4f 的 dist 叠在 eb906075 上，保留 nginx 配置与门户登录页）、Gateway `localhost:5555/rlark@sha256:31c318f95902d30a2bb083a0be53aaa75b93a0abf8e847350d1133cbccd7d57c`（0947e4f 叠在 6f8e5cca 上，含静音呼叫与 s1u-robot v1.8.8 目录）、station-api `localhost:5555/rlark@sha256:cccc1a99e4af915fe1f171c482341e708906432be6c3db7f71cc052e84bb6dc6`（0947e4f 叠在 c91d0386 上，补 400 拒绝原因日志）、station-controller `localhost:5555/station-controller@sha256:464d41887201604e3a94727bff44b3956d0851399922c40a2978b939d9e5818d`（6bcc404 叠在 15b195aa 上）。`sitenetworks` CRD 补 `leavesLocalOnly`，`SiteNetwork/default`（generation 45，备份 `legacy/sitenetwork-before-leaves-local-only-20261202.json`）`lab` 设 `leavesLocalOnly: true`。原环境文件 `control-plane.env.bak-pre-0947e4f`。`s1u-robot` 仍为 20:35 经 Gateway PUT 滚出的 `rlark/s1u-robot@sha256:820ab27ce03877bbb324f0e5b4fda5911859bbc6aa4f7f77c4aac83c9301f8eb`（Addon generation 69）。
- 2026-12-03：只换控制台，`localhost:5555/rlark-ui@sha256:17cdb8f9cecb10a5ddd21cac2357c7fd5d82fc756bff86ca743405bb6ce3d08d`（a784b52 节点列表与场站筛选，和 PR17 的 1dc5f5a4 一起构建，dist 叠在 1ec17ab0 上，nginx 配置不变；原环境文件 `control-plane.env.bak-ui-1ec17ab0`）。PR17 还没并入 astribot/main，下一个换控制台的也要带上它。
- 2026-12-03：集群的物理位置（2006800）。Gateway `localhost:5555/rlark@sha256:a3791125df354ac22fec986431692baa9041fc65c361c2b27cd5bf6c6c5d959f`（2006800 的 gateway 叠在 rlark-gateway-netobs e7f73ee0 上；网络观测已在 astribot/main）、控制台 `localhost:5555/rlark-ui@sha256:043c7686b372d28544ac4f996094b21ac55e3ebdd62c3a69249756d153984fea`（2006800 合 PR17 1dc5f5a4 的 dist 叠在 17cdb8f9 上）。原环境文件 `control-plane.env.bak-location-e7f73ee0`。
- 2026-12-03 09:5x：异常只算确认的故障并写明原因（a4be3d3）。控制台 `localhost:5555/rlark-ui@sha256:c62c67ec1ed9b0de582a9da55b53e5ad770f23597252d71619acbe3f932b126c`（a4be3d3 合 PR17 1dc5f5a4 的 dist 叠在 043c7686 上；原环境文件 `control-plane.env.bak-alert-043c7686`）；`rlark-robot-s1u-01` 的 `s1u-robot` `image` 换成 `rlark/s1u-robot@sha256:2ae4d99c0e0976888a553b92779480c2b45dcbd20fea30649c3dde8612e0171c`（`power.py`、`cameras.py`、`orin.py` 叠在 32156aea 上，Addon generation 73，v1.8.8 和 `deviceImage` 不变）。换时没有 Run、没有机器人被占用。
- 2026-12-03 10:0x：审计集成（c423588）、期望回位的原因与退出（b5a285d）、`s1u-robot` v1.8.9（b9d7506，电源容器挂相机锁）。Gateway `localhost:5555/rlark@sha256:59f6c7f4aaf422afc68f8b09c5c10ffc7286d96869f997b7eef073806fe6d391`（b9d7506 的 gateway 叠在 a3791125 上，内含 v1.8.9 目录）、控制台 `localhost:5555/rlark-ui@sha256:3dad2e233442ddb25e18840f69e49b7091192ac5d4bbb15e0df13f6d85aaf83e`（b9d7506 的 dist 叠在 c62c67ec 上）；原环境文件 `control-plane.env.bak-b9d7506`。`rlark-robot-s1u-01/s1u-robot` 经 Gateway PUT 升 v1.8.9（generation 74）：`image` `rlark/s1u-robot@sha256:debb64ddc98c2454965c34af9d83f0c134e8cf3fc4787114ab3660447eb11535`（b9d7506 的 `/s1u` 叠在 2ae4d99c 上），`deviceImage` Fleet 5d7a0b5a 的 `fleet/robot@sha256:af4be55061279e1748b6790f4ba12296f992b7cfebf2c96796b64de153501db7`（底座 base-a981c6a795bd 未变），`orinPayloads` 的 quest-bridge `bed1ec3681fb…`、lamp-bridge `af977088fcaa…`（都是 5d7a0b5a，只在站点仓库）。station-api、station-controller、agent、station-gateway 没换：审计里它们的改动（扫描 id、路由发现的 host key、只走本地的叶子）留给下一次整套发布。
- 2026-12-03 10:2x：批量行只留“期望回位（N 台）”（efbabb3）。控制台 `localhost:5555/rlark-ui@sha256:bef06718daf18ca07db3226a208e88269dcc8b76b0ffb6a2cfa7cfc4cf4da293`（efbabb3 的 dist，含 1086417 开发机分类、PR17，叠在 3dad2e23 上），替换开发机分类会话 10:0x 换回的 94add8f1：那次换回是因为审计的呼叫与回位界面要配 b9d7506 的 Gateway，而这个 Gateway（59f6c7f4）一直在跑。原环境文件 `control-plane.env.bak-home-one-94add8f1`。
- 2026-12-03 10:3x：机群态势加“未启动驱动”“未上电”（ff459a1）。控制台 `localhost:5555/rlark-ui@sha256:d07f7f66459ef026646393951de4e6a84b7638460b477c5cce0d6edf0cf4ce68`（ff459a1 的 dist 叠在 bef06718 上）；原环境文件 `control-plane.env.bak-power-chips-bef06718`。
- 2026-12-03 10:4x：机群态势加“已回位”“未回位”（8f32f73）。控制台 `localhost:5555/rlark-ui@sha256:ee54bfee79c19a3e525b1e8fa380fea1e299fe7e8de5df97c405e06a77727918`（8f32f73 的 dist 叠在 d07f7f66 上）；原环境文件 `control-plane.env.bak-home-chips-d07f7f66`。
- 2026-12-03 10:3x：控制台 `localhost:5555/rlark-ui@sha256:2e577c592d985c49f6af266322c6ff56594a5de7bcbafadda8509536805a91be`（cd55016：厂商码中文、卡片厂商页面链接、占用按 robot-claim 计和“未占用”，dist 叠在 426aed3b 上）。426aed3b（10:25，“Station Shumoku-style topology”）和之后的 df2d2a61（10:39，“Station topology on the cd55016 console base”）都不在 git 里，换控制台的人要先把拓扑提交进 astribot/main，否则下一次换控制台会再把它盖掉。
- 2026-12-03 11:0x：归还厂商对接管开关之前接入的机器人可用（1571d7e）。Gateway `localhost:5555/rlark@sha256:33672cda108d5d7e94adf700699ef60544639a9632a1dd733026a714e8a2b229`（1571d7e 的 gateway 叠在 59f6c7f4 上）、station-controller `localhost:5555/station-controller@sha256:c2e3168a608bb58bdc463e53c0846583108da0b40c5d4e0cfddb782ed940a965`（1571d7e 的 station-controller 叠在 464d4188 上，同时带上审计里控制器的改动）；原环境文件 `control-plane.env.bak-holder-1571d7e`。控制台的中文拒绝原因（1571d7e）没上：现网 df2d2a61 带着不在 git 里的拓扑。
- 2026-12-03 01:4x–02:0x：开发机分类（1086417）。`rlark-dongguan-dev`、`rlark-shenzhen-gpu` 的 `rlark-system/rlark-agent` 换成 `registry.rlark.internal:5443/rlark/agent@sha256:fe0841c2714315db2927a8d24b6b39dd31c93b4b67bb61f608aa3a59711a6039`（1086417 的 agent 叠在 c3c12e39 上；用 `rlarkctl release copy --to source` 拷进金山云仓库，这两个站点从 10.254.240.2 拉），其余集群仍是 c3c12e39，那里的节点打了开发机标签会被旧 agent 去掉，下次整套发布补上。控制台 `localhost:5555/rlark-ui@sha256:94add8f16f101c6bc303e3daf5cf0241335b626571a9336c865e44918b23f768`（1086417 合 PR17，叠在 043c7686 上；中间约 3 分钟是 b9d7506 合 PR17 的 5f4509ab，已换回：审计合并的呼叫与回位改动要配它的 Gateway）。原环境文件 `control-plane.env.bak-devcat-043c7686`。
- 2026-12-03 11:4x：只换控制台，`localhost:5555/rlark-ui@sha256:df5a192b965897666d9989f620b366ef114e2face92817de36845ded5f9542fc`（2662795：节点只显示显示名，机器人旁边是完整本体 SN；dist 叠在 6f7a2a97 上，中间一版 9226b6a5 是 e1ce0f2）。原环境文件 `control-plane.env.bak-names-6f7a2a97`。6f7a2a97（11:13，“Station topology on the cd55016 console base”）里的场站拓扑不在 git 里，这次按用户要求照样上线、拓扑随之没了，作者提交进 astribot/main 后重新构建即可恢复。
- 2026-12-03 12:5x–13:5x：相机与时钟（38be908 … 8534cc6），`rlark-robot-s1u-01/s1u-robot` 经 Gateway PUT 只换 `image`（v1.8.9 不变，generation 75–81，`deviceImage` 和 `orinPayloads` 是 Fleet 那边同时换的，没动），最后是 `rlark/s1u-robot@sha256:1047bbf97130c5799028294c6798cb8bbdb7a33cb6e0726a15980ed01a5aa963`（`cameras.py`、`repair.py`、`power.py`、`orin.py`、`clock.py` 叠在 debb64dd 上，六层）。内容：驱动 5 分钟重启不了的相机 `stuck`（s1u-012：Orin 的厂商节点没注册到 ROS master）；从 Orin 的 USB 掉了的相机先把 hub 空端口断电重上（实测 054、081、090、321 的腕部相机回到 USB；012、081、090、093、133、135、321、330 的头部相机回不来，要现场断电）；一起没画面的相机算驱动没了，不计各自的阶梯、不做 USB 复位；相机不在 USB 或厂商服务不在时整机修复直接从整机重启开始，不再关驱动、断电；时钟伺服增益降到 0.05（原 0.7，SNTP 的毫秒级噪声让 PTP 主时钟的频率一拍变 100 ppm 以上，同时全部机器人每两分钟报 12260000）。s1u 测试 121 通过。
- 2026-12-03 14:5x：归还厂商（698329d）。station-controller `localhost:5555/station-controller@sha256:94669b201b61d5dbe179d554e1253c991e54633d0bc5cb24943042171cbbee84`（main 的 station-controller 叠在 c2e3168a 上，含 5a4c09f 的 `Declare` 阶段）、Gateway `localhost:5555/rlark@sha256:87b07f584c99a026434949b70d92d1b559e915f38177a3b785e8d50b722d5777`（main 的 gateway 叠在 33672cda 上）；原环境文件 `control-plane.env.bak-return-c2e3168a`（只备份了 station-controller 换之前的那份，Gateway 原值 33672cda）。起因：接管开关之前入网的机器人 Machine 上没有 `spec.admit`，Gateway 写 holder 时缺 `clusterID` 被 API 拒绝（502）；Machine 重建后代数从头算，`join-<节点>-<代数>` 撞上旧 Machine 留下的同名记录，控制器把旧记录的结束当成这次的。313、314、347、147、352 的归还是直接写 Machine 的 `spec.admit` 做的，过程中删了四条旧的已完成记录（join-s1u-313-2、-347-2、-147-2、-352-2）。`s1u-robot` 的 `image` 14:1x–14:3x 又换了两次，现值 `rlark/s1u-robot@sha256:5f64dca16f4fe5c342f9192f685e127945454ad0348f8eaea8234535acaae7fc`（e9f5cbe：x86 上厂商账号和 root 的 known_hosts 跟随 Orin 的主机密钥，12260000 随之消失；连同 5a4c09f 的 `node_spec.py`）。
- 2026-12-03 15:1x：归还不再要手工（8d18a1c，补了 12-03 两种失败的测试：同名旧操作记录、最后一个操作记录已删）。station-controller `localhost:5555/station-controller@sha256:5abe0846bf7587d8eb2c6a8f7fa4332695ed38e1de00ca15cc4043cf94845dfd`（叠在 c2e3168a 上）。`s1u-robot` 的 `image` 换成 `rlark/s1u-robot@sha256:f9551e7ae75df32faa3c724a4d9d813836c06b5267719a6f7eab1b929e4b11a7`（66c39a2、a9ebabb：Orin 上 ptp4l/phc2sys 不在时 `s1u.rlark.io/orin-state` 为 `time_chain_down`，写明厂商启动脚本日志的最后几行；当时 029、081 如此）。
- 2026-12-03 15:2x：`s1u-robot` 的 `image` 换成 `rlark/s1u-robot@sha256:d3a416e3c8af89c2ea9c06682b93a6974521ff36bf05dac5b108242104ef06c2`（eaf5e75：Node 上没有安装声明时，节点调优按主机上安装器留下的记录补上，114、291、336 因此不再 not-ok；Orin 的 `time_chain_down` 不再让滚动停在 acting）。
- 2026-12-03 16:2x：卡片显示版本（f657174）。控制台 `localhost:5555/rlark-ui@sha256:f1d8b103f3766b391c637d9f032c9fff1ef75e0ea48da2acc10cc344c221b778`（main 的 dist 叠在 d77bebc4 上；d77bebc4 是 14:52 别人上的、带不在 git 里的代码，按用户要求覆盖，原环境文件 `control-plane.env.bak-versions-d77bebc4`）。`s1u-robot` 的 `image` 先后换成 `b72f78e4…`（各版本做成字段）和 `rlark/s1u-robot@sha256:0dafe01c1f73c684fc8956508ea4ecde900a184a023ac21c8dc0a50ee06965f3`（b3a1d8d：Orin 上 ptp4l/phc2sys 不在且机器人没人用时按厂商脚本的命令拉起；a8570b8：x86 的时钟容器在 192.168.0.10:123 应答 NTP，Orin 的 /etc/hosts 把 pool.ntp.org 等指向它）。`deviceImage` 每次 PUT 前后核对，没动。
- 2026-12-03 17:xx：卡片上卡住的相机用一句话说原因和怎么修（4e8d87e）。控制台 `localhost:5555/rlark-ui@sha256:01016a26ab358bdff34c51f19d101da4152788efd534c843aa7e2ac025de9e7e`（main 的 dist 叠在 f1d8b103 上；原环境文件 `control-plane.env.bak-stuck-f1d8b103`）。
- 2026-12-03 16:0x：按用户要求把 114、291、313、314、336、347 以外的机器人全部归还厂商，只用 `rlarkctl robot return`，没有手工：34 台里 33 台一次成功。s1u-135 被拒（Machine 仍指着 19 小时前停住的 join-s1u-135-1，读作 Admitted+问题，Gateway 只在 Joined 时看准入记录），修了 Gateway（05d1b5c）后同样一条命令归还成功。Gateway `localhost:5555/rlark@sha256:2d77e2d0a59507d746a061bc154ce33670efa3def3e69891cb34ea5f979d4362`（叠在 87b07f58 上）。同时 `s1u-robot` 的 `image` 换成 `rlark/s1u-robot@sha256:7b5729a462bd1c75f4a61aa190b5283b0c1e23c62df8fa06464084faad373dc6`（9786081：呼叫之后又回来的故障直接再呼叫，不再每半小时关驱动、断电、整机重启；Orin 状态里带厂商节点能否连上 ROS master）。
- 2026-12-03 16:44：`rlark-robot-s1u-01/s1u-robot` 的 `deviceImage` 换成 Fleet 7395fea6 的 `fleet/robot@sha256:5bf11a128e307ecb505a4d7f05c7882a6ac8a256389ff67d73b5f6eb061bbdaf`（FERT 网络测试的 hold 推理方式和 autopilot；底座 base-59d75d57262f 未变，金山云构建，`release copy --to site` 进站点仓库），经 `rlarkctl addon configure` 只改这一个值，generation 102，v1.8.9、`image`、`orinPayloads` 不变。原值 `61366a75…`（Fleet 3fefda9）也是发布之外换的，这里一并记下。

- 2026-12-03 19:15：控制台补上 Station 网络观测，从生产点名镜像 `localhost:5555/rlark-ui@sha256:53b8f92ed120db12c337f4a8ee837b14b5d82c6f517d79f9f596a50284327403` 增加一层静态资产，发布为 `localhost:5555/rlark-ui@sha256:ace6b24c9eb7bf46b7edf061cc8881c04ca8af74acf70eba211cc5b7a74943d9`。资产校验和内外网登录检查通过，Gateway、Station API、IAM、场站操作员服务和成员集群模板均保持发布前的状态。操作员范围沿用 #24 的限定成员。回退只将控制台改回上述生产点名镜像。
- 2026-12-03 19:39：`rlark-robot-s1u-01/s1u-robot` 的 `deviceImage` 换成 Fleet 06b40f22 的 `fleet/robot@sha256:b8f5fdd431a0748ca869b4adf04733f13050d4374e608d5be1debf368e57f805`（FERT 网络测试：attach 多一个可选字段 `autopilot`，协议版本仍是 4，旧客户端的 attach 照样收；底座 base-59d75d57262f 未变），经 `rlarkctl addon configure` 只改这一个值，generation 114，v1.8.9、`image`、`orinPayloads` 不变。原值 `75a62dd0…`（Fleet 469d7327）也是发布之外换的。
- 2026-12-03 20:3x：只换 Gateway，`localhost:5555/rlark@sha256:45a149d2e7abada41f0611366ac3cd9f7c842a1b2806077330cd2728479fd0de`（28cb20e 的 gateway 叠在 883ff702 上；原环境文件 `control-plane.env.bak-gateway-883ff702`）。17:26 换上的 883ff702 没有记录，它的 gateway 不含 05d1b5c：Machine 上没有 holder 的机器人（114、291、336）归还时被拒“the robot did not join held by its vendor or by RLark”。换上后 336 改为按占用拒绝；114 的归还被接受，但停在 Park：EntryUnreachable，它的入口设备 192.168.61.26 从 12-02 13:50 起不应答（经隧道 10.254.240.11 可达），归还只经入口登录。
- 2026-12-03 20:4x：只换 station-controller，`localhost:5555/station-controller@sha256:5aee36691019e8f58a18d8c130e59a005f42e6c2d090d13d8f3164273c3ac67b`（21ce14a 的 station-controller 叠在 5abe0846 上；原环境文件 `control-plane.env.bak-return-tunnel-5abe0846`）：归还的 Park 在入口设备不应答时经隧道登录 x86，再经 x86 的默认路由登录 Orin。114 随即用 `rlarkctl robot return` 归还（20:41），holder=vendor，33334 不再应答，厂商页面 5141 应答。
- 2026-12-03 21:4x–12-04 00:0x：45 台一起归还、接管、下电、上电、回位（a00ef7e … a6b5bb5）。`s1u-robot` 换到 v1.9.0（rollout 默认 all、交接脚本），取值 rollout=all，`image` 为 `rlark/s1u-robot@sha256:740755ffee91fbbd92bef876b367c4a954d5fd8fe8a953023e4f5ce05f12ac62`（main 422d50d 的 /s1u 整树叠在 11ac9e4f 上：管理机拉不到 docker.io 的 ffmpeg，整套构建不了；中间几版同样做法。20:5x 的 dc8d99a0 只叠了 power.py、缺 roll_call.py，重启过的 Pod 起不来）。Gateway `localhost:5555/rlark@sha256:4dcb0b77a7dfa7a3561c69bcbcb247b4498832e41c03ede7f058057f2a251f14`（a9ab56e 的 gateway 叠在 45a149d2 上，带 s1u-robot v1.9.0 包；原环境文件 `control-plane.env.bak-latency-5835b0f4-45a149d2`）。station-controller `localhost:5555/station-controller@sha256:013d46b15ca8dd58780844f562eabeffdf1fd93d643d76f3b8eaaddbeb9c8777`（dac4644 的 station-controller 和交接脚本叠在 5835b0f4 上）。server008 上机器人集群 kube-apiserver 的内存上限 2Gi→6Gi、请求 768Mi→1Gi（a6b5bb5；静态 Pod 清单和 `/var/lib/rlark/control-plane/patches/kube-apiserver+strategic.yaml` 同改，原清单 `/var/lib/rlark/control-plane/kube-apiserver.yaml.bak-oom-2048`）：12-03 它在每次 45 台一起交接时被 OOM 杀（13 次），峰值 2.42 GB。没上线：station-agent（a3d2391 首次上报不等对端探测）要整套发布；机器人集群的 rlark-agent 没换：现网 `rlark/agent@sha256:c4fc402a…`（12-03 17:55 起）是没有记录的叠加，带 git 里没有的 robotoperator（`rlark.io/robot-power-target`、`robot-restart-target`），所以 Updater 默认“全部一起换”（a00ef7e）还没在那里生效，s1u-robot 的 Pod 仍按先 1 台、再每批 10% 换（45 台约 2 分钟）。
- 2026-12-04 00:0x–00:3x：机器人集群 `rlark-system/rlark-agent` 换成 `registry.rlark.internal:5443/rlark/agent@sha256:38fb37d984690f03f2505d409d675c8c99a0e84084c181cc86263b715f9d1eb2`（main 2d1afd7 的 agent 叠在 c4fc402a 上，用户同意；c4fc402a 多出的 `rlark.io/robot-power-target`、`robot-restart-target` 投影在集群里没有节点用，git 里也没人读；回退把镜像改回 c4fc402a），Updater 默认全部一起换由此生效：`station-system/station-agent-host` 换成 `rlark/station-agent@sha256:1df31089c94a5cdb5c2169c647bd9bcb0902df38883e7609089d944f55f9a21f`（a3d2391：首次上报不等对端探测，叠在 aafc8b53 上），46 个节点 22 s 一起换完。station-controller `localhost:5555/station-controller@sha256:dc16e8c2c27015ce157e449539ca3122a8968a88b0e34885b6b4a0606f0bd088`（f7e805e：idle.sh 先发 SIGTERM）。`s1u-robot` v1.9.1（523d912：关驱动到下电等 15 s；f7e805e：厂商控制进程不应答由修复流水线整机重启），`image` 为 `rlark/s1u-robot@sha256:07c325f866a8b039b3e335db21bb40e178d5f47e0e71aa5d21218ef746926941`，45 台 25 s 一起换完；Gateway `localhost:5555/rlark@sha256:502c3315c72336138c01c3aabc433a1cf3c608f049330810f294316c44c3cf51`（523d912，带 v1.9.1 包）。
- 2026-12-07 13:08：只换 rlark-server，`localhost:5555/rlark@sha256:b86a11654fa30bfdd5ba355383573dbc05e7d73a31b6f462c34b7e88e3fa3d40`（f5449d8 的 server 叠在 cf58b4b5 上；原环境文件 `control-plane.env.bak-tunnel-cf58b4b5`）：集群 agent 没有隧道会话时 `/api/proxy/<集群>/api/kubernetes/` 回 503 而不是退到节点 agent（管理机重启后相机 403 的原因），server 记录隧道起止。f5449d8 里 agent 等本机 apiserver 的改动还没上线（agent 镜像未换），随下一次发布。
- 2026-12-07 13:1x：掉电后机器人时钟只能慢追（现网 v1.9.1 的 tuner 在 `reboot=never` 时不停驱动跳时钟）。v1.9.2 的三个文件（`node_tuner.py`、`power.py`、`cameras.py`，与现网镜像 main-523d912 的 `/s1u` 只差这三个）叠在 `07c325f8` 上，`rlark/s1u-robot@sha256:3facd33a94328c7295f85548e4edba6a65884aa3e0265c52666bb1ba42b6a571`（tag fast-v1.9.2），`rlarkctl addon configure s1u-robot --values image=…` 只换 `image`（版本仍记 v1.9.1），41 台换上，之后除离线的 291 外时钟全部 locked。电源服务钉 CPU 的那一处不在这个镜像里，随下一次整套发布。
- 2026-12-07 13:40：只换 `rlark-robot-s1u-01/rlark-system` 的集群 agent（Deployment `rlark-agent`），`registry.rlark.internal:5443/rlark/agent@sha256:750934b2f302074c452a60c421b925fa947bac52ed2d744f603fa8f080a0bee7`（f5449d8 的 agent 叠在 38fb37d9 上；经 server 代理用管理员证书 PATCH 镜像）：启动时等本机 apiserver，不再预检失败就退出。别的集群的集群 agent 和所有节点 agent（`nodeAgents.image` 仍是 f245e5e8）没换，随下一次发布；那次发布要从现网的这些镜像生成，不能从上一个发布文件回到旧摘要。
- 2026-12-07 20:1x：只换控制台，`localhost:5555/rlark-ui@sha256:8b63daf03a9913779039cab6e87a624c12eea70ff482fc6356215c8f0cf5be3e`（tag `main-2fff005`：2fff005 的 dist、`login.html` 和 `rlark-ui.nginx.conf` 替换整个页面目录和模板，叠在 d18a9076 上；原环境文件 `control-plane.env.bak-names-guest-d18a9076`）。管理机现在是 192.168.60.173（`ssh 5090`），文件在 `/home/server/rl/management`。换下的 d18a9076 是 12-05 20:01 从 192.168.61.171 上的手机卡片 CSS（#279，叠在 #206/#239 Guest 页 43e7482b 上，再叠在 12-03 18:58 的构建上），这里没有记录，源码也不在 git 里；它比 2662795 早，机器人卡片因此又显示 `· s1u-012` 而不是完整本体 SN。这一版把那几层的内容都写回了源码：手机卡片（6d99010）、换账号与 `/assets/` 要会话的代理配置（62b02c0）、Guest 操作员页（2fff005）；现网那版较旧的网络观测页不搬，27005b9 已是它的新版。回读：`/` 302 到登录、`/login` 200，场站节点卡片显示 `S1U-012 · XCSU21TAA002000012`。Guest 账号的页面没登录看过。回退把 `RLARK_UI_IMAGE` 改回 d18a9076 再 `docker compose --project-name rlark --env-file control-plane.env -f rlark.compose.yaml up -d --pull never --force-recreate --no-deps rlark-ui`。
- 2026-12-07 20:4x：只换控制台，`localhost:5555/rlark-ui@sha256:88715e1fba6177197b05f09b7b3586d1191c408775081778bc4158f68210f9cf`（tag `main-16d237a`：相机的设备版本按 lsusb 的写法 51.13，单独一行；做法同上一条，叠在 8b63daf0 上；原环境文件 `control-plane.env.bak-camera-version-8b63daf0`）。
- 2026-12-07 22:1x：只换 station-controller，`localhost:5555/station-controller@sha256:0677555597537000ae51f7a8a4ede4868c32984f7e67531f19eacdce4e2e79c1`（tag `main-8e1be32`：8e1be32 的二进制叠在 dc16e8c2 上，插件目录不变；原环境文件 `control-plane.env.bak-rejoin-uid-dc16e8c2`）：机器人的“重新加入”把 NetworkEnrollment 的 Node UID 带上，此前每次都停在 “member Node UID does not match the requested UID”。291 换上后过了这一步，停在 Preflight：Orin 后面的 x86（192.168.0.10）No route to host，347 同样；要现场给两台的 x86 上电或接好线，再点“加入”。
- 2026-12-08 14:5x–15:0x：离线归还（179c664、e08e8e0）。`machines` CRD 加 `spec.admit.offline`（release 身份 server-side apply，原 CRD 存 `release/machines-crd.bak-offline.yaml`）；station-controller `localhost:5555/station-controller@sha256:30e3c8ea7dfae001858aa6242b62c8d5dd2edd373fb27f0c3700b8048b973070`（叠在 0677555 上）、Gateway `localhost:5555/rlark@sha256:6dae2a445d2486bc80a829a88bb0a05239a3eb83c05ed87e8bcd2d11e2007aec`（叠在 9aca58f9 上）、控制台 `localhost:5555/rlark-ui@sha256:cf73d5c72b2ac40c1b76bfc9af95545ca03592a895557292ab7bcc63e05881d9`（叠在 44877d7c 上）；原环境文件 `control-plane.env.bak-offline-return`。不应答的机器人用 `rlarkctl robot return --offline`（或卡片上归还停住时的“离线归还”）：Preflight、Drain、DeleteNode、Hold，NodeAdmission 记 `station.rlark.io/handover-owed`；它再在隧道上应答时 held-robot 收回 Machine 的 offline，带机器人的归还做完 Park 并清掉标记。093、330、347、291 这样归还。
- 2026-12-08 16:5x：时钟判定计入测量误差（f18b68c）：超出期望再多半个往返才算 Off。station-controller `localhost:5555/station-controller@sha256:2e9606d2743699201acc2359c8c9fd7fe5884c3132b4954324d0ed7d853201db`（叠在 30e3c8ea 上）；原环境文件 `control-plane.env.bak-clock-round-trip`。
- 2026-12-09 17:43：五个集群的 agent 换上形状（f38f583：内存上限 4Gi、pprof 只开在 127.0.0.1:10381），镜像不变；用 `rlarkctl release state` 读出现网再 `apply --to`，只有这五项变化。
- 2026-12-09 18:20：`rlark-robot-s1u-01` 的集群 agent 换成 `registry.rlark.internal:5443/rlark/agent@sha256:bccd71bc7c9d7ec599250c2771bd16b51d7e4a8996ada6b4f607dcedf2eda679`（1432cab 的 `agent` 叠在 750934b2 上，在管理机构建，推 `127.0.0.1:5443`，和站点仓库同一份存储，没拷金山云）：隧道转发在对端半关后不再无限期等写（摄像头流让 agent 两天涨到 33 GB）。其余四个集群仍是原来的 agent 镜像，下一次发布带上。两次 `apply --to` 都停在 `node-agents`：`rlark-agent-node` 有 Pod 在它不再管的节点上，原来就有，和这次无关。
- 2026-12-09 21:03：其余集群的 agent 也换上 1432cab 的 `agent`（同样叠在各自现网镜像上，在管理机构建，推站点仓库后 `release copy --to source`）：`rlark-baidu-5090`、`rlark-ksyun-gpu`、`rlark-dongguan-encode` 是 `rlark/agent@sha256:aad1153c2c086a3149408ea56f0a5dca5cb0f93f8d99fa6709b1ee5eb9be184e`（叠在 c3c12e39 上），`rlark-dongguan-dev`、`rlark-shenzhen-gpu` 是 `rlark/agent@sha256:8542c8837acefdfb73c6794ea2cb929b41518e10df83fd49890a160efcee95a9`（叠在 fe0841c2 上）；新集群 `rlark-dongguan-encode` 同时换上形状（4Gi、127.0.0.1:10381）。`apply --to` 只有这六项变化。
- 2026-12-10 00:56：`rlark-robot-s1u-01/s1u-robot` 只换 `image`（v1.9.7 不变）：`registry.rlark.internal:5443/rlark/s1u-robot@sha256:402f615be240d599c354de6457a4761d9ef2edf54a3b8710b129f2373a31f272`（a43bb7c 的 `node_profile.sh`、`orin.py` 叠在现网 bfbffb88 上，在管理机构建，推 `127.0.0.1:5443`，没拷金山云）：x86 的账户还不认识 Orin 时节点调优的 apply 不再中途退出，SSH 公钥页的公钥照样放上（s1u-141）。
- 2026-12-10 08:0x：机器人的 VR 头显（e34fefe）。`rlark-robot-s1u-01/s1u-robot` 升到 v1.9.8（只多 VR 的说明），`image` 换成 `registry.rlark.internal:5443/rlark/s1u-robot@sha256:ca81a69c9dbe98a75efa228e6048fceddfd1bb9515606aba422c7e5212595ee5`（`orin.py` 叠在现网 402f615b 上，推 `127.0.0.1:5443`，没拷金山云），`deviceImage` 不变；Gateway `localhost:5555/rlark@sha256:fec5bbbc196ce1d0235f27bb7faddbf766df625cf7b99608edeb5270e432d212`（50c73b5 的 gateway 叠在 b2b25336 上）、控制台 `localhost:5555/rlark-ui@sha256:e2890b6bc7f9547765bb5ee5dc8a9495041808d21f2522d76ae044b44bd08b81`（a0fc5b5 的 dist 叠在 988682d2 上，含现网 0594bcc，nginx 配置不变）；原环境文件 `control-plane.env.bak-vr-state`。同一个 v1.9.7 的目录内容一变，网关就拒绝再发布它（`give the changed item a new version`），所以改了 `addon.yaml` 的说明也要升版本。
- 2026-12-10 11:2x：时钟不看 Run（190768a，用户 12-10：RLark 的运维不看 Runner 占用）。`rlark-robot-s1u-01/s1u-robot` 只换 `image`（版本仍记 v1.9.8，仓库里的目录是 v1.9.9，下一次整套发布带上）：`registry.rlark.internal:5443/rlark/s1u-robot@sha256:ad4153d274ef7714c5ab0f72876e59d142ffe3a3e40fd77e9982025158bc58f7`（`clock.py`、`power.py`、`node_tuner.py` 叠在现网 ca81a69c 上，三个文件换前和主线一致；在 5090 构建，推 `127.0.0.1:5443`，没拷金山云）。驱动停着就跳时钟，不管认领和在用标记；驱动在跑、差 100 ms 以上的由节点调优停驱动、跳、再启动，期间电源容器扣下 Run 的认领、等设备层放掉会话，结束后还回去；开机后驱动等时钟锁住，谁占着都等。

## 回退

```bash
rlarkctl release apply -e environments/live.yaml --to /home/server/rl/management/release/runs/<时间>-before.json --back
```

`--back` 倒序走标了 `back` 的阶段（先 server，再各 agent）。CRD 和 Station 的放置不退；一个发布删掉的 CRD 字段或枚举值，旧版本不再接受，有这类对象在用时不要退过这个发布。

## 不在发布构建里的镜像

- `csi-driver-rclone` 的 KS3 版：
  ```bash
  astribot/csi-rclone-ks3/build.sh /abs/new/dir   # 单测 + 静态编译出 rcloneplugin
  docker build -f astribot/csi-rclone-ks3/Dockerfile --build-arg BASE=<仓库>/csi-rclone/csi-driver-rclone:v0.2.0 \
    -t <仓库>/csi-rclone/csi-driver-rclone:v0.2.0-ks3.4 /abs/new/dir
  ```
  新摘要写进 `pinned.yaml` 的 `csi-rclone`，在 `addons` 阶段上线。替换插件 Pod 会断开该节点所有 rclone 卷。Addon 设了 `nodeUpdateStrategy=OnDelete` 的集群，确认没有 Pod 在用卷后逐个节点替换；默认的 `RollingUpdate` 下，新的 `rcloneImage` 会自己滚完每个节点、断开所有挂载，所以发布新摘要前先看各集群的取值。
- 2026-12-10 12:0x：RLark 的运维不等 Run（5cbac65，用户 12-10）。`rlark-robot-s1u-01/s1u-robot` 升到 v1.10.0（DaemonSet 去掉 `whenIdle`），`image` 换成 `registry.rlark.internal:5443/rlark/s1u-robot@sha256:2402a5ab09083d8cbdca613e00fa5821f92049907386f75408bdd257d97c9405`（5cbac65 的 `/s1u` 四个目录叠在现网 ad4153d2 上，在 5090 构建，推 `127.0.0.1:5443`，没拷金山云），43 台 2 分钟内一起换上；Gateway `localhost:5555/rlark@sha256:1622c3b8e5a9513f85f0706da88c08a900fb738b579908c524ffe10b633cf53b`（5cbac65 的 gateway 叠在 fec5bbbc 上）、控制台 `localhost:5555/rlark-ui@sha256:7caa51584e322cfeb1e4d96539cd8b8ec65ff0d963b3e354de5329e4582f7c10`（5cbac65 的 dist 叠在 e2890b6b 上）、station-controller `localhost:5555/station-controller@sha256:2d6551e61cb9bbd42b4b93861b08e3ac7446076fe0aa0010ce4793c5aa7069c0`（5cbac65 叠在 2e9606d2 上）；原环境文件 `control-plane.env.bak-ops-no-run`。按钮下电、修复流水线、节点维护、人按的回位和点名先扣下 Run 的认领、等设备层放掉会话、做完还回去；归还厂商和移除节点不再因 Run 占着拒绝。station-agent（`station-gateway` 换程序和上联自愈不再看在用标记）没上线，随下一次整套发布。
- 2026-12-10 12:3x：卡死相机每小时重启驱动不再等 Run 放手（955b5a2，用户 12-10：运维 RLark 优先，相机掉了机器人本来就用不了）。`rlark-robot-s1u-01/s1u-robot` 只换 `image`（版本仍记 v1.10.0，仓库里的目录是 v1.10.1，下一次整套发布带上）：`registry.rlark.internal:5443/rlark/s1u-robot@sha256:c0d6ac61bcebc6e69c78810df4af09b342c3d4f3376d991c53caf8dbccf074a8`（`cameras.py` 叠在现网 2402a5ab 上，在 5090 构建，推 `127.0.0.1:5443`，没拷金山云），42 台已换上。
- 2026-12-10 14:3x：驱动起不来时 RLark 自己断电重来（5ff420b）。s1u-313 的驱动每次启动 1 秒内退出（厂商码 12280000 EtherCAT command update timeout），电源收敛只会一遍遍启动驱动，Run 等 RLark、RLark 只重试，两头堵；手动下电再上电后好了。现在连着 3 次启动驱动都没站住，修复流水线从“下电再上电”这步开始（再不行整机重启、呼叫），Run 占着也照做。`rlark-robot-s1u-01/s1u-robot` 只换 `image`（版本仍记 v1.10.0，仓库里的目录是 v1.10.2）：`registry.rlark.internal:5443/rlark/s1u-robot@sha256:bb2aee74b19428d99afc1f70c48ac2ea20c1fb6d0060c6945f271c3bbe744412`（`power.py`、`repair.py` 叠在现网 c0d6ac61 上，在 5090 构建，推 `127.0.0.1:5443`，没拷金山云）。
- 2026-12-10 15:1x：关节超限自动修（ebf59a6、e7f9f05）。s1u-313 的驱动起不来，根因是右臂 joint 5（手腕）停在 0.86、超出限位 0.78（14:10 遥操作中冲过限位），驱动每次启动自检 `joint encoder position out of limit` 就退出，12280000 只是控制器停了之后的心跳超时；断电、整机重启都动不了关节。另外修复的下电、重启两步其实都没做：设备层一个卡在“接入中”的 Run 会话 15 秒没放掉，步骤就放弃了（回位也一样）。ebf59a6：等 15 秒后照做（image `822ea0d1`，313 随后手动放宽限位、回位、改回，驱动在原限位下站住）。e7f9f05：电源服务在驱动退出时读驱动错误日志，修复流水线对“关节超限”先做新步骤 limit：厂商控制器配置里这个关节的限位临时放宽到所在位置外 0.1 rad、启动驱动、回位、改回原限位（服务中途重启也改回）、重启驱动。电源容器多挂 `/opt/astribot_ros/log/astribot_driver`（只读）和 `/etc/astribot_config/controller_config_s1`。`rlark-robot-s1u-01/s1u-robot` 升到 v1.10.3，`image` `registry.rlark.internal:5443/rlark/s1u-robot@sha256:16ff920ef74adfda4a6218b971f92546977226ced3a48b9bc72d8041a30c472c`（`power.py`、`repair.py` 叠在 822ea0d1 上）；Gateway `localhost:5555/rlark@sha256:e41a24bbb13dea5cf9dea024a139ff743b017c0bd20d22669a4411d4b4d67263`（e7f9f05 的 gateway 叠在 1622c3b8 上，带 v1.10.3 目录）；原环境文件 `control-plane.env.bak-joint-limit`。
- 2026-12-10 18:5x：同一台机器换了 Node UID 回来不再卡在 `Conflict`（a2465c2）。s1u-291 的 Node 对象重建后 UID 变了（`systemUUID` 没变），记录进了 `Conflict`、卡片报“冲突”，入网被拒；先用 `rlarkctl station forget-conflict` 清掉，下一次上报就重建记录、回到 Bound。现在 `systemUUID` 和记录一样的新 Node 直接接过记录（`Replaced`/`SameMachine`），只有换了一台机器（`systemUUID` 不同）才进 `Conflict`。只换 station-controller：`localhost:5555/station-controller@sha256:6b8f108a441da7edafe178725605a79591298ed1d59c72a51f76194584dbf99f`（tag `main-a2465c2`，a2465c2 的二进制叠在 2d6551e6 上，插件目录不变；原环境文件 `control-plane.env.bak-uid-heal-2d6551e6`）。
- 2026-12-12 12:0x：只换 Gateway，`localhost:5555/rlark@sha256:c5fc419de70d86ea23b06bfd6111f6e9eb4d55357a7368a202376931b6bd15f7`（f650cb7 的 gateway 叠在发布 ci-ec56f36-c3cba1d 的 `705c77c0` 上；原环境文件 `control-plane.env.bak-gateway-705c77c0`）：`GET /api/v1/robot-ssh` 对所有已登录账号开放。5090 上 `server` 的 crontab 每 10 分钟用 role=user 服务账号 `site-ssh-refresh`（token 在 `~/.config/rlark-site-ssh.token`）经 Gateway 跑 `robot_ssh.sh --refresh`。
- 2026-12-12 12:2x：只换 controller-manager，`localhost:5555/rlark@sha256:c1adb9241f4f6f7f3447373d11b84b14add9c09ae221f6f265ba578cce4bcc1f`（b396e36 的 controller-manager 叠在发布 ci-ec56f36-c3cba1d 的 `705c77c0` 上；原环境文件 `control-plane.env.bak-cm-705c77c0`）：留在已 delist 且 Agent 已断心跳的集群里的 Task 不再卡住 Job（8a49330、a6fc633）。Dashboard Job `jo-ddc63c5d7e124eec` 的 observedGeneration 从 127 跟到 132，百度的 phone-proxy Task 被删、在 `rlark-ksyun-gpu` 重建，Dashboard 换到 fleet 99cc4ba5。
- 2026-12-12 12:47：`rlark-robot-s1u-01/s1u-robot` 只换 `image`（v1.10.3 不变）：`registry.rlark.internal:5443/rlark/s1u-robot@sha256:0f652eb1ea5a250916e8a3e966d132371f90081eadac03edd85a3354bd39c611`（29335ff 的 `node_tuner.py` 叠在发布 ci-ec56f36-c3cba1d 的 `e03fb73a` 上，在 5090 构建，推 `127.0.0.1:5443`，没拷金山云），45 台一起换上（291 离线、090 卡在 kubelet 维护）。带两项行为变化：ce0cc6c（restart request 只要 kubelet 重启时只重启 kubelet，`reboot=never` 也照做）和 5c5ef92（做完、等待中或被拒的 restart request 不再挡住 Orin 载荷切换和跳时钟）。各 Run 都在 hold，换后 3 个 Run 的 Station 20 s 内回到 active。
- 2026-12-12 18:3x：只换 Gateway 和控制台（astribot/main 540371c：eae3c35 相机流按请求缩小、限码率，转发 scale、kbps；0cef36d 合入 cailiang 的站点流量下钻和离线卡片置灰）。Gateway `localhost:5555/rlark@sha256:98a439342668ecfca9816667fec734679fa96d6f8d940e89970fdf42e084eb74`（540371c 的 gateway 叠在 c5fc419d 上）、控制台 `localhost:5555/rlark-ui@sha256:7266e041bb03e2a55419620a608721b6141774b2fd904c107b098f234cfa1011`（540371c 的 dist、login.html 和 nginx 模板叠在 00e2b899 上）；原环境文件 `control-plane.env.bak-camscale-c5fc419d-00e2b899`。
- 2026-12-12 19:1x：`rlark-robot-s1u-01/s1u-robot`（v1.10.3 不变）先换 `deviceImage` 为 `registry.rlark.internal:5443/fleet/robot@sha256:9c1644ba32fc2485c068548d68368d96d6a87554c850082d150b9d67f9579d22`（Fleet main fe316808 + SDK 1586b20，构建 Job 已停；原值 7f126196），当时没有 Run；再在两个 Run 都 hold 时换 `image` 为 `registry.rlark.internal:5443/rlark/s1u-robot@sha256:6fc0bac5259e4a9390cda6c117c76efbc8cc21b7ed0b596eddd430980ea0557e`（eae3c35 的 `/s1u/device/cameras.py` 叠在 0f652eb1 上，推 `127.0.0.1:5443`，没拷金山云）。两次都是所有机器人一起换，Station 约 1 分钟内自动回到 active（Run 记 session.interrupted，没有 relaunch_pause）。s1u-090 的 Pod 12-09 起就停在旧版本，和这次无关。
- 2026-12-12 19:2x：`s1u-robot` 的 `image` 再换成 `registry.rlark.internal:5443/rlark/s1u-robot@sha256:d65eb3cb99e5c836b152a8ff0199e21d3b420e777a19851a27bd76ef65df98e4`（6127f28 的 `cameras.py` 叠在 0f652eb1 上）：机器人上的 OpenCV 4.2 的 imdecode 不认 IMREAD_REDUCED_*，6fc0bac5 的 scale=2 流仍是 1280x720；改成整帧解码后缩小。读回：s1u-029 head 的 scale=2&kbps=2000 流 640x360，约 1.8 Mbit/s。两个 Run 在 hold，Station 约 1 分钟内自动回到 active。
- 2026-12-12 19:3x：`s1u-robot` 的 `image` 换成 `registry.rlark.internal:5443/rlark/s1u-robot@sha256:c98fadf91ac1c272d875240568b932d03f2df355f07b3a623834f6a765f9d6e9`：astribot/main 5441eb3 的 `astribot/s1u/Dockerfile` 在管理机上整个重建（不是叠层；ROS、static-ffmpeg 取办公室仓库 `127.0.0.1:5443/mirror/` 的同一摘要，`--target test` 166 过），和 d65eb3cb 比 `/s1u` 只差 7fc2d97 的 `tuner/node_profile.sh`（NoMachine 不查更新、停掉 `nxrunner.bin --update`）。经 Gateway PUT 只换 `image`（generation 203，v1.10.3、`deviceImage` 9c1644ba 不变），所有机器人一起换，约 3 分钟 45 台 Pod 换好就绪（s1u-090 仍是 12-09 起的 device 未就绪、维护 failed；s1u-291 离线，节点 NotReady，Pod 还停在旧的 `image` 16ff920e、`deviceImage` d4c276b7，等它上线后由 DaemonSet 自动换上）。读回：45 台在线机器人的 `/usr/NX/etc/server.cfg` 都是 `UpdateFrequency 0`，节点报告里没有 NoMachine 那项；s1u-138、s1u-090 换上时还有一个下载进程，tuner 每分钟的 apply 停掉后 4 分钟内没再出现。

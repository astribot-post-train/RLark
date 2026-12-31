# 架构（AstriGuard · 基于开源 RLark）

> 对外品牌命名：**AstriGuard**（物理集群控制面，基于开源 RLark 分支构建）与 **AstriLoop**（异步学习管理面，底层包名 `fleet`）。为兼容现网集群，CRD Group（`rlark.io/v1alpha1`）、标签/注解（`rlark.io/*`）、服务名、`/rlark/` 路由与命令行工具 `rlarkctl` 仍保留原技术标识。

```
管理机 192.168.60.173（数采场的 5090，节点名 server008）
  docker compose：rlark-server、rlark-controller-manager、rlark-gateway（:19000）、rlark-ui（:80）、station-api（:18443）、station-controller
  另一组容器：kcp、数据库、本机仓库 localhost:5555（发布不动）
  site-registry 站点仓库（:5443）
        │ 场站隧道 WireGuard 10.254.240.0/24（station-gateway）
        ├── rlark-robot-s1u-01    机器人集群（S1U 的 x86），控制面在管理机上
        ├── rlark-ksyun-gpu       金山云
        └── rlark-baidu-gpu       百度云
```

成员集群以 kcp 里的 `Cluster` 为准。每个集群跑一个集群 agent（`rlark-system`，`--mode=cluster`）、每台节点一个节点 agent、Station 的 DaemonSet 和装上的 Addon。

## 控制面

`astribot/release/control-plane/rlark.compose.yaml` 定义控制面的服务（IAM 见 [iam](iam/deploy.zh-CN.md)），镜像都出自同一个发布：

| 服务 | 做什么 | 端口 |
|---|---|---|
| `rlark-server` | 官方 Server：agent 的连接、证书 | 8443、2222 |
| `rlark-controller-manager` | 官方控制器：Job、Task | — |
| `rlark-gateway` | REST 接口和我们加的全部接口（[swagger.yaml](swagger.yaml)）、新建集群、SSH 入网、机器人占用清扫 | 19000 |
| `rlark-ui` | 控制台（AstriGuard 主题与页面层：统一浅/深色 Design Tokens、任务管理顶部状态分段筛选与长名换行、集群/存储/镜像/IAM/系统配置/工作流与总览视觉一致），`/api/` 转给 gateway | 80 |
| `station-api`、`station-controller` | 场站节点（下面的“程序”）。宿主机网络；只靠 kcp、服务证书、Gateway 凭据和安装包目录，不在任何成员集群里，集群没了也能用它们重建 | 18443；controller 只听本机 18080（指标、写的文档级别 `/document-level`）、18081（探针） |

- compose 文件和 env 文件由发布写（`/home/server/rl/management/rlark.compose.yaml`、`/home/server/rl/management/control-plane.env`），机器上不手改。
- 每个组件用自己在 kcp 里的身份：`${R}/identity/<组件>/{kubeconfig,token}`，`R=/home/server/rl/management/runtime`。`rlarkadm identity issue --station --output-dir` 写出，`rlarkadm identity rotate` 轮换（一分钟内生效，不用重启）。
- Gateway 必须有 `--station-api-address`、`--station-api-ca-file`、`--station-gateway-credential-file`、`--station-api-bootstrap-url`、`--registry-browse-allowed-hosts`，缺一个不启动。
- Addon 目录：内置的编在程序里；`RLARK_ADDON_CATALOG_DIR`（`/home/server/rl/management/addons`）放别的版本，每版本一个子目录，5 秒内生效。
- 发布记录：kcp 里 `rlark-system/rlark-release-current`。新建集群时 Gateway 只从它取镜像和 Addon 取值。
- 管理机上人和 agent 的登录（都是 `server` 账号）共用一个上限：`astribot/release/management-user-slice.conf` 装在管理机 `/etc/systemd/system/user.slice.d/50-limits.conf`，`systemctl daemon-reload` 生效（内存 4G、超过 3G 先回收页缓存、换出 1G、4096 个进程）。超了只在登录里 OOM，不会把控制面、kubelet 和 pod 一起拖进换出。
- 管理机的内存按整机算（59.2G），三块加起来不超过整机：pod 由 kubelet 的 `kubepods.slice` 限在容量减 `systemReserved`（控制面引导的默认值，整机的八分之一，7.4G），所以 pod 最多 51.8G；剩下的 7.4G 是 `system.slice` 里的服务（compose 里的管理面、docker、kubelet，不含页缓存约 3.5G）和登录（上一条，最多 4G）。构建（`astribot/release/run.sh`）的 BuildKit 容器 6G 也在 `system.slice`，但每一步都等整机可用内存够 9G 才开始，pod 用满时它等着，不会把整机推进 OOM。
- pod 里 Fleet 的部分：常驻 Dashboard 约 3G（各自申请 2G 内存，见 Fleet 放置的 `dashboard_memory_bytes`，内核和 kubelet 最后才动它）；每个 Run 的 head 约 4G，加上它的每台机器人一个采集会话进程约 0.5G。4 个 Run、每个 12 台约 4×(4+12×0.5)=40G，加上 Dashboard 共约 43G，在 51.8G 内。Run 的 head 不设内存上限（放置的 `head_memory_bytes` 只是申请）：设了上限，超了被杀的就是整个 Run。

## 成员集群里的 RLark

- **集群 agent**：宿主网络，优先在控制面节点上，经隧道按名字 `rlark-server` 连管理面；Deployment 是 `Recreate`。它从 Addon 的包渲染 Addon，滚动节点 agent 和 Station 的 DaemonSet。
- **节点 agent**：在 Cluster 上声明，`PUT /api/v1/clusters/{id}/node-agents` `{"enabled", "image", "nodeSelector"}`（默认选 `rlark.io/enabled=true`）。集群 agent 建 DaemonSet `rlark-agent-node`。节点 agent 把 `/run/rlark/in-use/` 下的文件名写到节点注解 `rlark.io/in-use`。指标端口 10381，健康 10382。
- **滚动**：带注解 `rlark.io/rollout` 的 DaemonSet 是 `OnDelete`，集群 agent 先换一台，再每次换就绪节点的十分之一；关机的节点不挡别人；机器人不等 Run 放手（`rlark.io/rollout` 不带 `whenIdle`，用户 12-10：RLark 的运维不看 Runner）。
- **按节点放置的 Task**：Job 的 `placement.perNode: true` 加 `nodeSelector`，每台匹配节点一个实例（carrier `rlinf.io/kubernetes-daemonset`），`whenIdle: true` 只在 `rlark.io/in-use` 为空时替换。没有 head 的 Job 不组 Ray 集群。
- **跑一次的 Task**：carrier `rlinf.io/kubernetes-job`，版本 `v1`，参数只有 `completions`（同时跑几个实例，默认 1；每个实例的序号是 `JOB_COMPLETION_INDEX`）。集群 agent 建 `batch/v1` Job（`backoffLimit: 0`，Pod `restartPolicy: Never`），prepare 和 run 合成一段脚本，Task 按脚本的退出码结束：0 是 `Succeeded`，别的是 `Failed`（消息里有退出码）；几个实例有一个失败，整个 Job 就失败。拉不下镜像、排不上的实例让 Task 停在 `Pending`，消息是原因，不算失败。RLark Job 随 Task 变成 `Succeeded`（全部成功）或 `Failed`（有一个失败，别的 Task 继续跑完）；这两种结果不归档，删 Job 才清掉 Pod。跑完的 Task 不会再跑（agent 重启、成员集群的 Job 被删、跑完后的节点排空和集群排空都不会），要再跑就重启 Job；排空时还在跑的照常停掉，恢复是重新跑。Pod 建好后模板不再变，改了 Task 也要重启 Job 才生效。暂停会删掉 Job、停掉 Pod，恢复是重新跑。所在的 RLark Job 不能有 head。成员集群要支持原生 sidecar（Kubernetes 1.29 起默认；`KUBERNETES_SUPPORT_SIDECAR_FEATURE=false` 时 TensorBoard 和跨域网络的 sidecar 不退出，Task 不会结束）。

## Station（场站节点）

界面上叫“场站节点”：一台节点在场站里的记录（身份、心跳、入网），按节点名一台一条。“Station”这个词在 Fleet 里是 Run 的 station；CRD 组 `station.rlark.io`、程序名 `station-*` 是代号。

### 对象（kcp 管理面，`station.rlark.io/v1alpha1`）

| 对象 | 用途 |
|---|---|
| `SiteNetwork`（`station-system/default`） | 全站网络的唯一声明：地址池、场站、名字表、非叶子节点。改拓扑只改它：管理员 `GET`/`PUT /api/v1/station/site-network/spec` 读写 `nodes`、`names`、`sites` 三个列表（给了哪个换哪个，带读到的 `resourceVersion`，同一次写入；被别人改过回 409），schema 不认的字段被拒绝；算不算得出网络看 status 的 conditions |
| `NetworkEnrollment` | 场站节点：每台节点一个，在集群的命名空间里按 Node 名命名。spec 是身份（`nodeUID`、`systemUUID`：station-api 验上报的令牌时读到的 Node 的 UID 和 `status.nodeInfo.systemUUID`，不由 agent 自报；建记录时写入，名字转给另一个 Node 时由 controller 改写）、入网登记（公钥、自报地址；没有公钥的节点只有身份、不在隧道网里）和 `retired`（节点已删除）；status 分三块，各有一个写者：算出来的隧道文档（controller 的网络部分）、`observation`（agent 每 30 s 的上报：上报的 Node 的 `nodeUID` 和 `systemUUID`（控制台显示和搜索的 System UUID）、心跳、开机时间、隧道探测、网关版本，station-api 写）、`node`（`state` Bound / Offline / Conflict / Retired、重启次数、各条件，controller 写） |
| `NodeClass`（集群级） | 一类机器：标签和污点、命名、怎么在网上认出（discovery）、登录账号放哪（access）、上联（uplink，如机器人经 Orin 上网的脚本） |
| `Machine` | RLark 知道的一台机器：扫到的或自己登记的，管理员从这里勾选入网 |
| `NodeAdmission` | 一次入网许可：只存入网码的 SHA-256 和到期时间（公网的码还有它临时隧道的公钥，新集群控制面的码还有名字和网段）；兑换后留作这台节点的网络声明 |
| `NodeOperation` | 一次节点操作：`Join`（用 NodeClass 的账号登录装机）或 `Remove`（删除） |

身份规则：station-api 用 TokenReview 认出上报的 Pod 在哪台 Node 上，得到节点名和 UID。没有这台的记录就建一条；记录的 `spec.nodeUID` 等于这个 UID 就只写 `status.observation`。UID 不同（重装、换机）或记录已 `retired` 时，上报照写，入网登记回 409；这个名字的入网许可（NodeAdmission）兑换得比记录最后一次上报晚，controller 就把记录转给新的 Node（`status.node` 重来，许可上写注解 `station.rlark.io/self-healed`），否则 `status.node.state` 是 `Conflict`、入网被拒，管理员在控制台删除这条记录，节点下一次上报按新机器重新登记。

### 程序

| 程序 | 在哪 | 做什么 |
|---|---|---|
| station-api | 管理机的 compose；入网的机器经 `https://192.168.60.173:18443`，Gateway 经 `https://10.254.240.1:18443` | 节点上报（TokenReview 核对 Pod→Node，写进它的 NetworkEnrollment）、入网登记、发安装包和入网码兑换（`/b/<码>`、`/v1/bootstrap/*`）、节点凭隧道密钥取文档（`/v1/network/document`）和交断网记录（`/v1/network/link`）、扫描请求（`/v1/network/discovery-scan`）和结果（`/v1/network/discovered`） |
| station-controller | 同上 | 每台节点的在线状态和身份变化、每台节点的隧道文档、NodeClass、Machine、NodeOperation |
| station-agent | 每个成员集群的 DaemonSet | 心跳、登记公钥、取回文档、探测对端 |
| station-gateway | 每台节点 | 按文档维护 WireGuard 接口、对端、路由、`/etc/hosts` 里的站点名字、给 kubelet 的 `resolv.conf`、到场站网段的转发；每 10 s 协调一次 |

两个 DaemonSet，按节点标签 `station.rlark.io/network` 放置：

| DaemonSet | 标签 | 内容 |
|---|---|---|
| `station-agent-network` | `enabled` | agent + `wireguard` 容器（网关在 Pod 里） |
| `station-agent-host` | `host`（安装器装的节点） | agent + `gateway-program` 容器：把主机上的 `/opt/rlark/bin/station-gateway` 换成本镜像的版本（不等 Run 放手，起不来换回），维护 `/etc/rlark/station/station-api.json` 和 CA。网关本身是主机服务 `rlark-station-gateway.service`，在 kubelet 之前起来 |

### 网络

- 拓扑：叶子拨枢纽，枢纽之间按需互联，转发枢纽替叶子转发。没在 `spec.nodes` 里列出的节点都是叶子。
- `sites[]`：`clusters`、`reaches`（能拨到哪些场站的 `Site` 端点）、`mesh`（本站枢纽之间建隧道）、`relay`、`leafUplink`（同型号叶子共用的上联，如机器人经 Orin）、`discovery`（枢纽在 `ranges` 和自己接着的每个私有 IPv4 网段里按 NodeClass 的出厂主机密钥找未入网的机器，比 /22 大的网段只扫自己地址所在的 /22，不含公网、`st-*` 隧道、容器和集群接口；每轮最多 128 个并发探测，三个 /22 最多约 25 s，由管理员发起一次扫描；几台枢纽在同一网段时，本轮以先上报的枢纽为准）、`dns`、`names`（本站的名字，如 `registry.rlark.internal`）。
- 控制台“场站节点 → 扫描设置”保存 `sites[].discovery` 的扫描范围和拨号 Hub。手动扫描请求由 Gateway 保存为各站点的最新操作，包含操作 ID、开始时间和目标 Hub 的 NetworkEnrollment UID。目标 Hub 使用自己的 WireGuard 身份向 Station API 领取请求并提交结果。Station API 在入网记录上保存每个 Hub 的最终结果，在 Machine 入口状态中记录扫描 ID；任务 5 分钟后超时。中继继续使用 `from` 指定的管理面拨号源。旧版 `intervalSeconds` 配置仍可读取。
- `nodes[]`：`role: Hub` 加 `endpoints`（`Public` 谁都能拨，`Site` 本站和 `reaches` 它的场站能拨）、`relay`、`nodeAddress`（别人找它用的地址不是隧道地址时，如云上 VPC 地址）、`advertise`（经它可达的网段：`cidr`、`sites`、`forward`，见下面“转发到场站的网段”）、`uplink`、`publicKey`（还连不上 Station API 的节点先声明公钥；声明了就优先于节点登记的公钥，改它就是换钥）。
- 有上联（`uplink` 或本站的 `leafUplink`）的节点，文档里的 `uplinkRoutes` 是它拨的每个端点和本站 `dns` 的每台域名服务器各一条经上联网关的 /32 路由；站点不写 `dns` 时网关把机器自己的 resolv.conf 交给 kubelet，机器人上那份没有域名服务器，所以机器人所在的站点要写 `dns`。
- `names`：全站同一地址的名字，如各集群的 `cp.<集群>.rlark.internal`、`rlark-server`、`gateway.rlark.internal`。网关写进每台节点的 `/etc/hosts`（行尾 `# rlark names`）。
- 叶子也可以声明 `Site` 端点（不能有 `Public`，不能 `relay`）：本场站的机器直接拨它，它自己仍经转发枢纽到别处。用在只能上公网、但要和同场站机器人走局域网的机器（如编码机）上；它因此固定监听 51820，不再换端口。
- 连接规则：两台之间有隧道，当且仅当至少一方能拨到另一方（没有端点的叶子之间拨不到）；能拨的一方写端点和 25 s 保活；AllowedIPs 是对端的隧道地址加它的 `nodeAddress`、`advertise`，转发枢纽对叶子再加整个池。
- 默认 MTU 1380，接口 `st-wg0`，端口 51820。controller 每次算完检查任意两台之间有没有路，没有的列在 `status.unreachable`，条件 `FullyConnected` 为假。
- 网关只动自己的东西：只接管别名 `rlark-station-gateway/v1` 的接口；路由用协议号 242、metric 49321；对端逐个增删改，不动没变的会话；iptables 只动自己的两条链 `RLARK-STATION-FORWARD`、`RLARK-STATION-SNAT` 和进入它们的那两条。
- 网关取文档的顺序：agent 或自己从 Station API 取回的 → 私钥旁的 `last-applied.json` → 安装器写的静态文件 `/etc/rlark/station/bootstrap.json`（只有主机上的网关有，给不经隧道连不上 Station API 的节点）。有 `station-api.json` 时网关每 30 s 用自己的私钥向 Station API 证明身份取文档，所以 agent 不在时也能跟上控制面的变化。agent 登记拿到的和网关自己取的是同一份（枢纽的都带站点的转发令牌 `relayToken`），两边写同一个文件不会互相改；主机上的 `/run/station-network` 因此只有 root 和 agent 能读。
- 文档版本 `DocumentLevel`（`astribot/station/network/tunneldoc`，controller 和网关共用）：给文档加字段时加一（3 加了 `forwards`）；发布要等所有网关报到新级别才换 controller（阶段 `controller` 的 `gateways-understand`），所以提级别的改动分两次上线，见 [release.md](release.md)。

### “在线”是三件事

| 事实 | 条件 | 来源 |
|---|---|---|
| 心跳 | `Observed`，90 s 没有上报为 Offline | agent 每 30 s |
| 隧道 | `NetworkVerified` | agent 对每个在线对端经隧道建 TCP；对端自己离线不算失败 |
| RLark 节点 | `RLarkLinked` | 同名 Node 的 Ready |
| 重启 | `Rebooted`、`status.node.reboots` | 开机时间比上次晚 30 s 以上 |

### 部件停了会怎样

| 停的是 | 后果 |
|---|---|
| station-api、station-controller | 已有隧道不变；新节点进不来，地址变化不传播 |
| 某台的 agent | 它的隧道不变；主机服务形式的网关自己取文档 |
| 某台的网关 | 内核里的接口和会话还在，不再协调 |
| 转发枢纽 | 经它的叶子之间不通，叶子到其他枢纽不受影响 |

### 时钟

所有接入的节点（机器人、GPU、开发机，不管机器人归谁）的时钟都对着管理机比。管理机经隧道跟金山云两台（10-0-2-57、10-0-2-196，它们跟金山云内网的 NTP，公网连不到；离得远，RLark 只测不校，不会反过来跟管理机），发行版自带的公网源留作备用：`astribot/release/management-chrony.sources` 装在管理机 `/etc/chrony/sources.d/ksyun.sources`，`chronyc reload sources` 生效；`astribot/release/management-chrony.conf` 装在管理机 `/etc/chrony/conf.d/stratumweight.conf`，重启 chronyd 生效：自己丢了时间的源会报 stratum 10，加重 stratum 的权重让它输给别的源。期望写在 SiteNetwork `spec.clock`：测量往返不超过 10 ms 的（局域网）`localMaxOffsetMilliseconds`（默认 5），其它 `maxOffsetMilliseconds`（默认 50）。偏差只准到往返的一半以内（SNTP），所以超出期望再多半个往返才算 Off：机器人自己的上传把链路排满时往返近一秒，测出几百 ms 的偏差并不是时钟错了。

- 测：station-controller 每 30 s 经隧道向每台已入网节点的隧道地址 udp/123 测一次（SNTP，节点的 station-gateway 提供，节点上不另装东西），6 次交换取往返最短的一次，写进 NetworkEnrollment `status.clock`：`state`（`Aligned` / `Off` 超过期望 / `Unknown` 连续三次没测到，或管理机自己的时钟失去公网同步，`reason` 写明）、`since`、偏差、往返（误差不超过它的一半）、判定用的期望、测的时刻。状态变了马上写，没变一分钟写一次。
- 看：`GET /api/v1/site-nodes` 的 `clock`；控制台节点页“时钟”一行，超过期望是红的。
- 校：节点的 station-gateway（主机服务）每 16 s 对站点的时间服务（名字 `time.rlark.internal`，站点没有就是管理机 `gateway.rlark.internal`）测一次，一台机器的时钟始终只有一个东西在调：
  - 归厂商的机器人（`/run/rlark/in-use/vendor` 在、厂商的 `phc2sys` 在跑）：只调网卡时钟的快慢，最多 500 ppm（1 s 约 35 分钟），不跳；增益和“往返超过 10 ms 只按超出半个往返的部分调”与 `clock` 容器相同。时间服务连续三次不答，或 `phc2sys` 没了，留在学到的快慢上，不带补偏差的那部分；学到的快慢存在私钥旁的 `clock-servo.json`，重启接着用。
  - 归 RLark 的机器人：station-gateway 不动，由 `s1u-robot` 的 `clock` 容器校（见下面 S1U 的“时钟”）。
  - `phc2sys` 没在跑的机器人（归厂商，或私钥旁的 `restart-owner` 写着 `s1u-robot`）：不动，也不把它的授时服务指过来，否则 `phc2sys` 起来后两边一起调系统时钟。
  - 一台机器上有不止一个 `phc2sys`（按 argv[0] 数，拉起它的 sudo 不算）在写 `CLOCK_REALTIME`，不管机器人归谁：系统时钟来回摆几十毫秒，测到的偏差是混叠的，所以不测、不跳，网卡时钟的快慢归零（归 RLark 的由 `clock` 容器、归厂商的由 station-gateway）。station-gateway 的 SNTP 应答带“未同步”（leap 3），管理机连续三次不采用就是 `Unknown`、`reason` 以 `contested` 开头：控制台“时钟”一行是红的，Fleet 不占用这台机器人。原因是厂商的 `x86_sync.sh` 没有加锁，两次启动相隔不到一秒就留下两套 `ptp4l`、`phc2sys`；要厂商给脚本加锁；整机重启也能恢复。归 RLark 的机器人由 `clock` 容器修（下一条），归厂商的只测出来、不动。
  - 修（归 RLark 的，用户 12-01 允许）：条件和跳钟一样（驱动没跑、不归厂商；驱动在跑的由 tuner 做维护 `clock`，先停驱动，不看 Run 认领）。只结束多余的那几份：同一 `-s`、写 `CLOCK_REALTIME` 的 `phc2sys` 和那块网卡的 `ptp4l` 各留一份，别的进程一概不碰；`sudo`、`x86_sync.sh` 不发信号。留的那份：标准输出正被厂商 `ptp_monitor` 打开着的（每种恰好一份时），否则每种都留最新的，保证是同一次启动的一对（`ptp_monitor` 定期读的日志是哪个文件没有查到）。只发 SIGTERM，发之前重读 `/proc` 核对参数、启动时刻、父进程和输出都没变（pid 被别人用了就不发）；前后每份的 pid、参数、启动时刻、父进程、输出写进容器日志，上一次写进 `/run/rlark/s1u/clock-repair.json`。每次开机最多一次，又出现时只报不动，日志写明。下一轮重新测，网卡时钟从 0 ppm 调起。
  - 和时间服务往返不超过 20 ms 的其它机器：把它自己的授时服务指到时间服务（chrony 写 `/etc/chrony/sources.d/rlark.sources`，systemd-timesyncd 写 `/run/systemd/timesyncd.conf.d/rlark.conf`），每 16–32 s 对一次：timesyncd 默认会把间隔拉到半小时，几十毫秒来回摆。
  - 更远的机器（金山云、百度）：不动，它们自己的授时服务比跨公网测的准。
- 网关在 Pod 里的节点（`station-agent-network`）只测不校。

### 断网自愈

节点自己主动找 RLark，不等 RLark 发现它掉线（断了集群也够不着它）。`station-gateway`（`heal/heal.go`）每 30 s 向 Station API 要一次自己的文档（心跳），每轮看通往 Station API 的那个对端的握手（没有 `station-api.json` 的节点看它拨的全部对端）：3 分钟没有握手就算断网（不在去 RLark 路上的 hub 断了不算）。隧道通着而 Station API 3 分钟没应答，是控制面的事：记一条、不动手，否则控制面一重启全站机器人都会跟着重启。断网时每次断网按级别各做一次：

1. 上联：本机到 hub 的路由所在网卡没了 IPv4 地址或根本没有路由时，经管它的网络管理器重新拉起（`nmcli device up`，否则 `networkctl reconfigure`，否则网卡 down/up），租约和静态地址、路由随之回来。网卡地址和路由都在时不动（GPU 节点的训练网卡就在这种情况里）；机器归厂商（`/run/rlark/in-use/vendor`）时也不动，有 Run 在用不算理由。
2. 1 分钟后仍断：删掉自己建的 WireGuard 设备，同一轮按文档重建（新套接字、新端口、所有会话重来）。
3. 再 2 分钟仍断：请求重启。网关自己不重启机器，只写进 `link.json`，由管这台机器重启的组件来做；只有 `link.json` 旁的 `restart-owner` 写了组件名才请求（机器人上 `s1u-robot` 的 tuner 安装后写上，见下节；卸载时删掉）。其他机器（工作站、GPU 节点）不请求、不自动重启，记一条 `unowned` 动作，由人重启：断网的节点够不着 API server，没法先排空；RLark 的 Task Pod 不在 `/run/rlark/in-use` 里登记，网关看不出它在训练还是推理；工作站可能承载成员集群的控制面，重启它全站机器人都掉。重启后仍断的，下一次请求等 15 分钟，之后每次翻倍，最长 4 小时；连续通 30 分钟后清零。

状态在主机 `/var/lib/station/wg/link.json`（随重启保留）：`state`（up / down）、`since`、`rlark`（Station API 最后一次应答）和 `rlarkLost`、`uplink`、`restartOwner`（每轮从 `restart-owner` 读，空表示由人重启）、本次断网做过的级别、`restart`（`{id, at, why}`）、最近 10 条动作（时间都是 Unix 秒）。每种节点的网关在心跳的同一个 30 s 循环里，记录（去掉 `rlark`，它每次应答都变）变了就凭隧道密钥交给 Station API（`POST /v1/network/link`，204 才算交到，否则下一轮再交），没变也每 10 分钟再交一次（RLark Node 重建后注解就没了）；Station API 校验后写到同名 RLark Node 的注解 `rlark.io/link`（只有已入网的节点；这个注解归管理面，集群 agent 的上报不覆盖也不删）。网关 `GET /api/v1/site-nodes` 的 `link` 字段原样给出，控制台的节点列表、节点页和 Station 面板显示“断网自 … / … 恢复（断 N 分钟）”和最近的动作。记录要等隧道和 Station API 恢复后才到 RLark，断网期间实时的“断”看 hub 那边的 `links`：hub 听到它断了、而它上次报的 `restartOwner` 为空时，显示“需人工重启”；恢复后上次断网里有 `unowned` 的标“未自动重启”。

机器人的重启（`link_restart.py` 的 `relink`）不需要 API server，也不等使用者：断网时没有 Run 够得着机器人。仍是一次整机重启的维护：持有维护租约，电源容器停驱动、手臂缓落、`S1U_DRIVER_STOP_SECONDS` 后下电，然后厂商的整机重启（先 Orin，再 x86），所以 Orin 卡住或掉线也一起重启。另一个维护占着机器人时不做；急停按着或有硬件故障（电源容器写在主机 `/run/rlark/s1u/power-state` 的状态）时不开始。每个请求只向厂商要一次重启；`LOWER_SECONDS` 内没降下来、或要了重启后这么久还没重启的放弃，等网关下一次请求。比本次开机早的请求视为已做。tuner 装好 profile 后在主机 `/var/lib/station/wg/restart-owner` 写 `s1u-robot`，声明自己管这台的重启（`S1U_NODE_WANTED=removed` 时删掉）。

### 转发到场站的网段

`advertise` 写了 `forward: true` 的网段（如场站里的一台 NAS）在通告它的节点的网络上、不回隧道，那台节点替收到通告的场站转发：

- controller 在通告节点的文档里写 `forwards`：每个这样的网段一条，`sources` 是收到通告的场站（`sites`，空为其他所有场站）全部成员的隧道地址。新节点入网后自动在里面，不用改声明。
- 通告节点的网关按文档维护两条自己的链：`filter` 的 `RLARK-STATION-FORWARD`（`FORWARD` 第一条进入）只放这些源从隧道接口到这个网段、和回来的已建立连接；`nat` 的 `RLARK-STATION-SNAT`（`POSTROUTING` 第一条进入）把它们的源换成节点在这个网段上的地址（内核到这个网段的路由的接口和源地址），所以对面不用有回隧道的路由。链和文档不同就整条重写（`iptables-restore --noflush`，一次提交），相同就不动；文档里没有了就连同进入它的那条一起删掉。到这个网段的路由走回隧道或没有源地址时，这一轮协调失败。
- 没写 `forward` 的网段（各节点的 Pod 网段）只通告路由，不转发、不换源。
- 容器里的网关用 kube-proxy 镜像带的 iptables，按 kube-proxy 的办法选节点在用的后端（nft 或 legacy）；主机服务形式的网关用机器自己的 `iptables`。
- 收到通告的节点经隧道发出时源地址是它的隧道地址（路由不带源，内核取隧道接口的地址）；Pod 的流量由 calico 的 natOutgoing 换成同一地址。

## 我们加的 Addon

| Addon | 做什么 |
|---|---|
| `s1u-robot` | S1U 机器人 x86 的一切：节点规格、Orin、电源、相机、时钟、设备层、常驻 Station（下一节） |
| `site-registry` | 站点镜像仓库：`role=registry`（可推可拉，存储 `filesystem` 或 `s3`）、`role=cache`（拉取穿透缓存，回源 `upstream`）、`role=mirror`（每节点只读缓存）。密钥在一个 RLark 密钥对象里 |
| `registry-trust` | 每台节点 kubelet 所用 containerd 的 `certs.d/<仓库名>/` 写 `hosts.toml` 和 CA；containerd 2.x 的 `config_path` 是列表时改成第一个目录并重启一次运行时（安装包自己的 `containerd-fleet` 除外，机器人都是它）。状态在注解 `rlark.io/registry-trust.state` |
| `package-proxy` | 没有公网的站点取软件包的出口：只做 HTTP CONNECT、只放行 `allow` 里的域名，监听在节点的隧道地址上 |
| `csi-driver-nodepath` | 节点上已挂好的文件系统（如 KPFS）当存储：核对挂载类型后 bind mount 进 Pod，给有它的节点打 `storage.rlark.io/<sc-id>=true` |
| `storage-relay` | 把一台节点上已挂好的目录（如 KPFS）以 SMB（只应答站点隧道网段、要账号；Samba 绑不到 WireGuard 地址，所以听所有地址）共享给挂不上它的集群，见下面的“中继” |
| `shared-workspace` | 团队共用目录 `/mnt/shared_workspace`：`role=server` 的集群在一台节点上建独立逻辑卷并用 Samba 共享，`role=mount` 的集群把它挂到每个节点（人的电脑）自己的文件系统里。只应答 `allowFrom` 里的站点隧道地址，不设账号；文件在每台电脑上都显示为本机那个人所有。节点用内核的 cifs 挂，不装软件，掉了 30 秒内重挂 |
| `nvidia-gpu` | GPU 节点：NVIDIA Container Toolkit 装进运行时并设为默认，加设备插件；节点只需自带驱动 |
| `node-ingress-shaping` | 云上推理节点的入向整形：IFB 加 CAKE 把所选网卡（默认路由那块）的入向限到略低于云给的带宽，队列从厂商的深缓冲移到本机，机器人的推理请求不再排在 KS3 大下载后面；`exempt` 网段（云内网）不限；没有 `sch_cake` 时用 htb 加 fq_codel。用节点自己的 `tc`（经 `nsenter`），镜像是发布的 busybox；被删掉就重新挂上，Pod 终止时全部撤掉 |
| `video-relay` | 相机视频转发（[设计](camera/relay-design.zh-CN.md)）：`rlark-tools video-relay`，每一路有人看时只拉一份，经 WebSocket 发给所有浏览器（端口 8890）；能不能看由 Fleet 或 RLark 按观看者自己的 cookie 回答，每 10 秒再问。机器人所在集群的那份从机器人的 18892 拉 `small`、`hd` 给内网；金山云的那份（`upstream`）只从前一份拉 `small`，经公网 HTTPS 入口给公网，`viewerRate` 是它发给所有人的总上限。填了 `uplinkInterface` 时另有一个容器在隧道网卡出向用 HTB 把去 `uplinkNetworks` 的合计限在 `uplinkRate`、其中视频最多 `videoRate` 且最后走 |
| `node-kernel` | 已入网节点的内核模块和 sysctl（安装器的 `kernel()` 只在入网时跑）：在所选节点上 `modprobe`、设 sysctl，并写进节点的 `/etc/modules-load.d`、`/etc/sysctl.d` 保证重启后还在；每 60 s 核对，被改了就重设，Pod 就绪 = 全部读回是声明的值。机器人、relay 主机和云端 hub 用它开 `tcp_bbr` 并设为默认拥塞控制。用节点自己的 `modprobe`、`sysctl`（经 `nsenter`），镜像是发布的 busybox |
| `node-ssh-keys` | 「SSH 公钥」页上的公钥放到机器人和容器节点（`rlark.io/container-node`）以外每个节点的账户（取值 `accounts`，节点上没有的跳过）：网关把公钥写成 Job Secret `robot-ssh-keys` 发到每个集群，Addon 只读挂载，每 30 s 只换 `authorized_keys` 里注释以 `rlark-operator:` 开头的行，页上删掉的下一轮撤掉；Pod 启动时把节点的主机公钥和账户写到 Node 注解 `rlark.io/ssh-keys`，`GET /api/v1/robot-ssh` 的 ssh_config 和 known_hosts 连机器人一起列出。机器人的由 `s1u-robot` 放 |
| `rdma-device-plugin` | 有 RoCE 网卡的节点（金山云 8×400G）：向 kubelet 报 `rdma/hca`，按 PCI 设备号选网卡，存储网卡不给。Job 有两个及以上带 GPU 的实例时，controller-manager 下发 Task 自动加一个 `rdma/hca`、`IPC_LOCK` 和 Addon 的 `environment`（NCCL 变量），并用节点网络（RoCE 网卡的地址是节点的），Job 不用写，也不用 privileged；走不了 RDMA 就报错，不退回 TCP。节点间网络会忘掉空闲会话的集群（百度云）写 `peers`，每个节点一直给对方的 UDP 4791 发小包保活。入网不自动装，给有 RoCE 的集群单独装 |

官方的 `csi-driver-rclone` 我们加了 `nodeUpdateStrategy`、`nodeImagePullPolicy`、`controllerNodeSelector`、`nodeTpsLimit`；镜像用 `astribot/csi-rclone-ks3` 的补丁版（`v0.2.0-ks3.5`）。`writeback.patch` 对所有挂载生效：挂载自己的 rclone 选项（`transfers`、`buffer-size`、`low-level-retries`）在读写和写回里都生效，写回并发是 SMB 32、S3 8；卸载卷时等缓存全部写回，没写完就报错、卷保持挂着、Pod 停在 Terminating，kubelet 会一直重试。缓存在插件容器里，插件重启、换 Pod 或节点重启时没写回的文件会丢。`ks3-integrity.patch` 只对 `ks3-*.ksyuncs.com` 生效：不把 KS3 分块上传的 ETag 当 MD5（KS3 的这个 ETag 不是内容的 MD5，否则 close 报 EIO）、改用长度和 CRC64 校验、HTML 的 429 和 408（错误码 `Request Timeout`，KS3 没在时限内收完请求）交给 rclone 重试、改名覆盖时先删目标、每个卷用自己的 remote。

Addon 的包：装或更新时，Gateway（或发布命令）把“名字@版本”发布成集群管理命名空间里的不可变 ConfigMap `addon-package-<名字>-<版本>`；集群 agent 只从包渲染，每个 generation 一次，结果在 Secret `addon-rendered-<名字>`。参数可以写 `requiredWith`：另一个参数有值时本参数必填。

### s1u-robot

一个 DaemonSet，选 `rlark.io/robot-model=s1u` 的节点。新机器入网后自动套上，没人登录机器人或 Orin。

| 容器 | 源码 | 做什么 |
|---|---|---|
| `tuner` | `s1u/tuner/` | 宿主机符合节点规格（宿主机线程让出设备层的核、CPU 和内存预留、kubelet CPU 管理、调频、调度参数，关掉 NoMachine 的自动更新：它的下载常年占一个核）；需要时重启 kubelet（维护，不等 Run 放手：电源容器先扣下 Run 的认领、等设备层放掉会话，做完还回去）；发布自检结果 |
| `orin` | `s1u/orin/` | 经机器人内网维护 Orin：上网单元、相机 USB 规则（Orbbec `2bc5`、RealSense `8086`）和按序列号的单路相机 USB 复位、adb 密钥、`orinPayloads` 载荷 |
| `power` | `s1u/device/power_service.py`（`power.py`、`robot.py`、`monitor.py`、`convergence.py`、`restart.py`、`pose.py`、`home_movement.py`、`desired_home.py`、`node_link.py`、`operator_commands.py`） | 电源对账（下面）；把占用镜像到宿主机文件 |
| `video` | `s1u/device/cameras.py` | 机器人相机的唯一出口和看护：一直订阅本机体的各路相机，只读 HTTP（端口 18891），没画面的相机按阶梯自动恢复（下面） |
| `clock` | `s1u/clock/` | 把 x86 和 Orin 对到站点时间源（`timeSource`） |
| `device`、`station` | `deviceImage`（Fleet 的镜像）的 `/device/start`、`--station` | 设备层、机器人上常驻的 Station。声明了 `deviceImage` 才有 |

和其他组件的接口：

| 东西 | 在哪 |
|---|---|
| 期望电源 | 节点标签 `rlark.io/robot-power` = `off`/`powered`/`ready`（没有按 `ready`），后面带设定时刻（毫秒），经 Gateway `PUT .../robots/power`（一次多台，同时写；晚写入的旧请求回 `superseded`，不盖后来的）或控制台改 |
| 电源现状 | 标签 `rlark.io/power-state`（`off`/`powered`/`ready`/`estop`/`fault`/`unknown`），注解 `rlark.io/power` |
| 电源服务 | 本机 socket `/run/rlark/services/s1u-power.sock`（`GET /power`：厂商状态码读出的状态、`restart`、`desired`（生效的期望 off/powered/ready）、`waiting`（为什么没在收敛，没有为空串）、`station`（机器人站的位置，如 `4-1`，取节点标签 `rlark.io/place`，没有就取 `rlark.io/robot-place`，再没有就取 `rlark.io/station`，都没有为 null；灯桥按它喊“四排一号”）、`station_mark`（节点注解 `rlark.io/station-mark-set` 的 `{mark: disabled/repair, reason, by, at}`，没有为 null），后两项取自最近一次 watch 到的节点；`POST /power {action, reason}`、`POST /pose {action: check / start / stop}`：按一下回位（初始姿势），`check` 发 3 秒许可、`start` 凭许可起动后自己走完、`stop` 后 5 秒内不再起动；进度在注解 `rlark.io/power` 的 `pose`；网关 `POST robots/pose` 经 Server 的 `nodeproxy` 和该节点的节点 agent 转到这里） |
| 占用 | 节点标签 `rlark.io/robot-claim`；`power` 盯着自己的节点，一秒内写到 `/run/rlark/s1u/claim`（`{"holder"}`，没人持有时没有文件）。RLark 不受 Run 约束（用户 12-08）：有人按回位、或在 Run 占用时调低期望电源，`power` 先不写这个文件（设备层一个控制周期内结束该 Run 的会话、停住并保持，不再接受它接上），等 `s1u-device` 标记消失再动手；回位结束就写回，调低的则一直不写，直到期望电源再被设置或换了别的 Run（宿主机 `power.json` 的 `yielded` 记着）。其间 Run 的 `bring_up` 回 409 `taken` |
| 在用 | `/run/rlark/in-use/<组件>`：Station 服务 Run 时写 `fleet-station`，设备层有会话时写 `s1u-device`，内容写明 Run（`... Run <id> ...`）；上电、驱动在跑不算在用 |
| 重启 | 认领者经 Gateway `POST .../nodes/{name}/robot-restart {level: driver/power, holder, request_id}` 写管理面注解 `rlark.io/robot-restart`，agent 带到集群 Node；`power` 每个 id 只做一次（宿主机上 `restarts.json` 记着最近 32 个已开始的 id 和 holder，旧 id 再写一遍也不重做）：停驱动 → 等手臂缓降（`S1U_DRIVER_STOP_SECONDS`）→［power：下电 → 等 10 s］→ 上电起驱动到 ready。认领不是 holder、有标记不属于它的 Run、设备层还有会话（`s1u-device` 标记在：会话可能正驱动机器人，先释放）、有维护时失败并写原因。期望电源不动。进度在注解 `rlark.io/power.restart` 和 `rlark.io/power` 的 `restart`：`{id, level, holder, phase: lowering/raising/done/failed, error, at}`，socket 的 `GET /power` 也带 |
| 维护 | 租约 `/run/rlark/s1u/maintenance`；标签 `rlark.io/maintenance-state`，注解 `rlark.io/maintenance` |
| 相机 | 标签 `rlark.io/camera-state`（`ok`/`recovering`/`degraded`/`stuck`），注解 `rlark.io/cameras`（和 `GET /cameras` 同一份 JSON），只在变化时写；节点事件 `CameraDriverRestart`、`CameraUsbReset`、`CameraStuck`、`CameraBack`；看画面经 Gateway `GET .../nodes/{name}/cameras…`（下面） |
| 自检 | 设备层写 `/run/rlark/s1u/self-check.json`；标签 `rlark.io/self-check-state`，注解 `rlark.io/self-check` |
| 机器人是谁 | tuner 从标签 `rlark.io/robot-id`、`rlark.io/robot-body` 写 `/run/rlark/s1u/robot.json` |
| Station 名 | 管理面节点标签 `rlark.io/station`（三位数字，如 `336`；早先的机器人是 `S01`…）：station-controller 准入机器时按节点名里的号给（`s1u-336-x86` 是 `336`），别的机器人占着就给第一个空着的，记在 NodeAdmission 的机器自有标签里；经 Gateway `PUT .../nodes/{name}/station` 改（集群内唯一，准入记录和节点一起改） |
| 位置 | 机器人站在场地哪个位置（「排-号」，如 `2-3`）：节点标签 `rlark.io/place`，`s1u-robot` 的相机服务从头部画面里双手的位置标签认出来，每 30 秒看一次。还没认出的机器人（如头部相机坏了）可以由人填 `rlark.io/robot-place`（Gateway `PUT .../nodes/{name}/robot-place`、`rlarkctl robot place` 或控制台详情，一个位置一台，空串清掉），认出后以认出的为准。控制台场站页一行 5 台，默认按位置排，没有机器人的位置画成空位；不知道位置的排在最后 |
| 相机标定 | 应用（Fleet 的 `robot.calibrate()`）测出每个相机相对设计位置的修正，记在网关的 PostgreSQL 里，按机器人本体 SN：每一轮、每个姿势（action、关节角、读到的标签）、每张图。写的人是占着这台机器人的 Run（占用的 holder 和申请人都对上）或 operator。结果一写就生效：注解 `rlark.io/robot-calibration`（结果加这一轮的 `id`，应用照它修正相机）；三个相机（`head`、`left_wrist`、`right_wrist`）都有修正、没有不合格、又有姿势记录，才带标签 `rlark.io/calibrated`（标定日期），否则去掉。控制台的机器人卡片有标签就显示“已标定”；详情里看生效的标定和不合格的原因，点开历次标定看每个姿势的图、action、关节角和读到的标签。误差合不合格由应用判。换过或碰过相机 RLark 看不出来，要人清掉（控制台详情，或 `rlarkctl robot set-calibration <节点> ""`）；哪一轮生效也按 SN 记在数据库里（`in_force`）：归还厂商等会删掉节点，注解和标签跟着没了，机器人接回来、新节点报出 SN 后，网关在一分钟内自动放回；清掉的不会放回。图片没有清理策略。接口：`GET .../nodes/{name}/calibrations`（最近 50 轮）、`GET .../calibrations/{id}`、`GET .../poses/{number}/pictures/{picture}`、`PUT .../poses/{number}`、`PUT .../result`、`PUT .../nodes/{name}/calibration` |
| 位置标签 | 一个位置（「排-号」，每排 5 个，最多 24 排）左右夹爪各有自己的 AprilTag（36h11），贴在站在那里的机器人夹爪上，看到就知道它在哪个位置；机器人换了位置就换贴。黑框边长 16 mm（剪下来连白边 18 mm），左手 ID 是 20 + 2×((排−1)×5 + 号−1)，右手再加 1。桌面标定板是 300–334（35 个，30 mm），只有一页，所有位置共用。查询和打印：`GET /api/v1/place-tags`（`format=json/pdf/desk`，`rows` 默认 24）、`rlarkctl robot place-tags / place-tags-pdf / desk-pdf`、控制台「机器人型号目录」页 |
| 地址 | 节点 `status.addresses` 里 `InternalIP`：机器人的隧道地址（10.254.240.x），设备层 `:33334`、厂商页面 `:5141` 在这个地址上；浏览器从控制台开厂商页面，`http://<控制台地址>:5141/<隧道地址>/`（rlark-ui 的 nginx，operator 和 admin）：厂商脚本写死了 `ws://192.168.0.10:5143/ws`，直接开隧道地址时姿态不动，连接超时后报“网络已断联”。相机的 WebRTC offer（厂商写死 `192.168.0.11:5100`）经 `POST /api/v1/vendor-pages/{隧道地址}/offer` 送到这台机器人的 Orin（Machine 的入口地址），画面由浏览器和 Orin 直连，所以要和 Orin 在一个网里看 |
| 时钟 | `clock` 容器按 `timeSource`（站点 Hub 的隧道地址；每台节点的 station-gateway 在自己隧道地址的 udp/123 用 SNTP 给出本机时间，Hub 的就是站点时间）微调网卡时钟；驱动没跑时，差 1 ms 以上（扣掉半个往返）就跳，不管有没有 Run 认领、在用（用户 12-10：RLark 的运维不看 Runner；只有归厂商的 `vendor` 标记在时不跳，只慢慢调）；掉电重启后第一次测到就跳到 1 ms 内，电源容器启动驱动前最多等 30 s 等它锁住（谁占着都等）。学到的网卡快慢存在机器的 `/var/lib/rlark/s1u/clock-servo.json`，容器重启、掉电回来接着用，时间服务不答（每 2 s 重试）时保持这个快慢；往返超过 10 ms（链路排满，`imprecise`）不跳，只按超出半个往返、能确定的那部分偏差调快慢（每次交换最多等 2 s），好时钟不会被排队拉偏，真偏了的照样拉回。驱动在跑、差 100 ms 以上（扣掉半个往返）的由 tuner 做维护 `clock`（停驱动 → 跳 → 启动驱动），不管 `reboot` 是 `idle` 还是 `never`，也不管有没有 Run 认领、在用（只降到上电；维护期间电源容器扣下 Run 的认领、等设备层放掉它的会话再停驱动，维护结束还回去，Run 自己接回；否则一直就绪的机器人差几百秒要按 500 ppm 追好几天）。标签 `rlark.io/clock-state`（`locked` = 偏差加半个往返在 1 ms 内；`imprecise` = 往返超过 10 ms、测不准；`contested` = 不止一个 `phc2sys` 在写系统时钟，节点不符合规格，见上面“时钟”），注解 `rlark.io/clock-report`（`offset_ms`、`round_trip_ms`…） |
| 规格和机体 | `/etc/rlark/s1u/node_profile.env`、`bodies.json` |
| Orin 主机密钥 | 标签 `s1u.rlark.io/orin-state`；密钥变了由人把注解 `s1u.rlark.io/orin-host-key-confirm` 设成新指纹 |
| 重启机器人 | 节点标签 `rlark.io/restart-request` 设一个新值（同一个值只做一次），作为一次维护做（`reboot` 是 `never` 也做；节点只差 kubelet 重启时只重启 kubelet，别的规格不符时拒绝）；结果在注解 `rlark.io/restart-request-state`：`done` 是重启完成，`failed` 是被拒绝或没做成的原因，之后不再自动重做，要重启就再设一个新值 |
| 无人下电 | 参数 `powerOff`：`unattended`（默认）tuner 自己下电再重启；`attended` 电机带电的要等人在 RLark 上下电 |
| 放行 | 参数 `rollout`：`all`（默认）所有机器人一起做维护，`paused` 都不做；进度在标签 `rlark.io/rollout-state`、注解 `rlark.io/rollout` |

端口（都在主机网络上）：

| 端口 | 绑定 | 做什么 |
|---|---|---|
| 18891/tcp | 节点地址（站点隧道的，`status.hostIP`） | `video` 的只读相机接口；由 Gateway 经成员集群 API 的 Pod 代理访问，本机的 `h264` 从这里读 JPEG |
| 18892/tcp | 同上 | `h264` 容器（`s1u/device/camera_h264.py`）：相机的 H.264，每个请求一个 FFmpeg，`GET /<画面>/<画质>`；只由机器人所在集群的 `video-relay` 拉 |

电源的控制只走 `/run/rlark/services/s1u-power.sock`。

相机（`video`，`s1u/device/cameras.py`）：
- 视角四个，顺序固定：`head`、`torso` / `wrist_left`、`wrist_right`（2x2）。厂商名 `head_rgbd`（Orbbec Femto Bolt）、`torso_rgbd`（Orbbec Gemini 335）、`left_wrist_rgbd`、`right_wrist_rgbd`（Intel RealSense D405）。机体的视角在 `bodies.json`：`s1u` 四个，`s1u_observer` 只有 `head`、`torso`。
- 从启动起一直订阅 `/astribot_camera/<厂商名>/color_compress/compressed`（`rospy.AnyMsg`，不解码），留最新一帧 JPEG、收到的时刻和帧率。
- 每路状态只看话题本身：`ok`；`slow`（低于 10 帧每秒持续 30 s）；`stale`（0.5 s 没有帧；阶梯和墙用 5 s）；`absent`（启动以来没见过）。厂商的 `/astribot_error_code/multi_error_code` 只留最后一个码，不用。
- 接口（只读）：

| 路径 | 回答 |
|---|---|
| `GET /cameras` | `{state, cameras: {<view>: {state, fps, age_seconds, step, attempts, next_attempt_at, last_action, last_result, reason, diagnosis, usb, usb_advice}}, updated_at}` |
| `GET /cameras/<view>.jpg` | 最新一帧 JPEG（头 `X-Age-Seconds`）；机体没有这路 404，还没有帧 503 |
| `GET /cameras/<view>/stream?fps=N&scale=S&kbps=K` | `multipart/x-mixed-replace`，相机自己的 JPEG 原样转发，N 为 1–30（默认 10）；S 为 2、4、8 时每帧在机器人上按宽高的 1/S 重新编码（默认 1，原样），K 为码率上限 kbit/s（默认 0，不限，墙的流也认），供隔着机器人上行看的一方（Dashboard 的完整画面）把上行留给 episode。画面超过 5 秒没有更新就结束，已经这么旧时回 503；墙是所有格子都这样时 |
| `GET /body-state` | S1U Addon v1.7.3 起提供。视频进程订阅实际关节和端点状态，按型号和硬件变体返回最新快照，各组独立标记等待、实时和过期。Gateway 核对场站记录、节点 UID 与 Addon Pod 归属后，向管理员返回快照。 |
| `GET /cameras/wall.jpg`、`/cameras/wall/stream?fps=N` | 四格拼图 640x360（每格 320x180），没有新鲜帧的格子是黑的，N 为 1–10（默认 5）；只有这里和按 S 缩小的流解码 |

- 所有相机一起 0.5 s 没有帧是厂商相机驱动没了（崩了、刚开机）：马上叫它启动，每次掉线只叫一次（还在跑的厂商不会再启动）。
- 自动恢复阶梯（不管有没有 Run 在用都做；每一步在节点上记一条事件）：容器启动后 90 s 内不动手。每路相机各在阶梯的一级上，按它自己 `stale`/`absent` 连续 30 s 算（比一次驱动重启的黑屏长，谁重启的都一样，别的相机的重启让它黑屏不算）：① 重启厂商相机驱动（`/astribot_system_monitor/camera_control_command` False，2 s，True；所有相机约 25 s 没画面；每次调用 30 s 不答算失败），最多 3 次，间隔 60 s 起翻倍、最长 900 s；一次重启算给所有还没用完 3 次的没画面相机；厂商服务不在不算一次，也不翻倍，一分钟后再试。厂商服务连续 5 分钟调不到（重启一次都做不成），这几路相机直接 `stuck`，原因写“相机驱动重启不了（…）：Orin 上的厂商程序没有连上机器人，需要整机重启”，交给整机修复流程；之后仍每 45 s 调一次，服务回来就启动驱动（s1u-012 12-03：一次整机重启后 Orin 上的厂商节点没有注册到机器人的 ROS master，四路相机在“恢复中”停了 14 小时，整机修复因为相机还在恢复一直不接手）。② 经 Pod 内共享目录 `/camera` 请 `orin` 容器对这几路做 USB 复位（`reset-request {id, cameras: 厂商的相机名}` → `reset-result {id, ok, detail, reset, missing, finished_at}`，`reset`、`missing` 是复位了的和 USB 上没有的相机，复位没跑成时两个都没有；`orin` 按 Orin 上 `/etc/config/camera_info.json`（相机名 → 序列号）找到序列号对应的设备，经 usbfs `USBDEVFS_RESET` 复位，同一个 id 只做一次，容器重启也不重做；`orin` 动手前画面回来了就撤回请求，`video` 容器重启时也撤回上次的请求；请求收到回答或不再等（300 s）就收回，`orin` 那边出错或超时也写回答，同一个请求只做一次），再重启一次驱动（也算给其余还有重启次数的没画面相机）；复位的时刻从这次重启结束算；复位后换了设备号回来的算复位成功（内核这时可能报 No such device），等它最多 15 s。复位没跑成（ssh、Orin、`orin` 300 s 不答）不重启驱动，按这路相机的间隔（之后翻倍）再请；USB 上没有这路相机的（12-03：十台机器人上相机从 USB 掉了而 hub 还在，有的就在 USB 复位之后），`orin` 以 root 把所有 hub 的空端口断电 3 s 再上电（usbfs 对 hub 发 ClearPortFeature/SetPortFeature PORT_POWER；有相机在用的端口不动），之后在 USB 上找到的相机算复位成功、照常重启驱动；仍然没有的才 `stuck`，原因写“Orin 的 USB 上没有这路相机…hub 端口断电重上也没回来，需要现场查线或断电”；有 hub 端口连着却没有设备应答时写“相机在 USB … 有连接但不应答（USB3 链路坏）”和依次要做的事，诊断里带 camera_info.json 的序列号、USB 上不在名单里的相机和总线上的 hub。这样 `stuck` 的相机之后在 USB 上出现了（重插、Orin 断电重来），从阶梯开头重来。③ `stuck`：相机需要断电或 USB 复位。USB 复位后 5 分钟内又停的相机直接 `stuck`，原因写“疑似硬件：USB 复位后 N 秒又停，需要断电或现场检查接线”，头部再写上依次检查的部件（s1u-03 11-21：头部彩色流每次复位后只撑 25 秒到 3 分钟）。`stuck` 的相机退出阶梯，直到它又连续 5 分钟有画面（只回来一下又停的仍是 `stuck`），或改接到别的 USB 口（`/camera/usb` 里的路径变了；复位只改设备号），从阶梯开头重来；其余相机照常走各自的阶梯。`stuck` 后每小时重启一次驱动，不看有没有 Run 在用（用户 12-10：RLark 的运维不看 Runner），每次让好的相机断帧约 25 秒；头部每次回来几十秒到半小时。这次每小时的重启会让还在工作的相机一起黑屏，黑屏超过 30 s 时按“全部一起断”再重启一次驱动；这种重启不把每小时的间隔缩短（只有厂商服务调不到时才每 45 s 再试），两者不再互相触发（s1u-147 12-05：2 分钟里重启了 6 次驱动）。整机重启（控制台的“重启”、断电再开）后 ROS master 重启，相机容器从头开始；控制台的启动/关闭驱动不重启 ROS master，不解除 `stuck`。进入 `stuck` 时经 `/camera` 请 `orin` 诊断（`diagnose-request {id, cameras}` → `diagnose-result {id, cameras: {厂商名: 一行诊断}, finished_at}`）：在不在 USB 上、在哪（路径、速率、经几级 hub）、厂商相机进程 `astribot_camera_main` 在不在、Orbbec SDK 打开的相机（接口驱动 `usbfs`）在 `~/Log/OrbbecSDK.log.txt` 尾部彩色和深度流还在不在；诊断写进这路相机的 `diagnosis` 和事件 `CameraStuck`（`orin` 300 s 不答也发，写明没答；Orin 上没有 SDK 日志时写“没有日志”）；回到阶梯时记事件 `CameraBack`。`orin` 每分钟把各路相机在 USB 上的位置写到 `/camera/usb`（`{厂商名: {path, device, speed, hubs}}`），报告里每路的 `usb`；腕部相机和头部在同一个根口下时给这路腕部 `usb_advice`（两者的路径、该对调哪两个插头）：头部的深度帧突发占满链路，挤掉腕部的帧，每次几秒到二十秒，短于阶梯的 30 s。只有接线不改状态；这路腕部 300 s 平均低于 20 帧而头部不低时直接 `stuck`，不再重启驱动，接线改了才解除。头部的 `usb` 另有 `stops`（近一小时流停了又被 `uvckeep.so` 接回的次数），有一次就给头部 `usb_advice`（次数和依次检查的部件）。一路相机连续 5 分钟有画面，它的阶梯才回到起点：时好时坏的相机接着往上走，不会每回来一下就从头重启驱动。只有 `slow` 的相机：只做 ①，每小时最多一次。机器人的 ROS master 重启了（进程号变了），`video` 容器自己退出由 kubelet 重启（rospy 不会在新 master 上重新订阅），`stuck` 随之清空。
- 节点状态：标签 `rlark.io/camera-state` = `ok` / `recovering`（有相机没画面，或 `stuck` 的相机有了画面但还不到 5 分钟）/ `degraded`（只有帧率低的，或头部的流近一小时因 USB 错误停过至少 5 次又接回；只供人看，不触发修复，也不挡 Fleet 的 Run）/ `stuck`，注解 `rlark.io/cameras`；agent 把它们带到管理面的 Node 上。
- Gateway：`GET /api/v1/rlinf.io/v1alpha1/nodes/{name}/cameras`、`.../cameras/{camera}`（`<view>.jpg`、`wall.jpg`）、`.../cameras/{camera}/stream?fps=N&scale=S&kbps=K`（`<view>`、`wall`；查询只转发这三个），`?namespace=<集群命名空间>`；鉴权同 `robot-claim`（登录即可）。Gateway 在成员集群里找这个节点上的 `s1u-robot` Pod，经 API 的 Pod 代理（`/api/v1/namespaces/rlark-system/pods/<pod>:18891/proxy/cameras…`）转发，流不缓冲。控制台站点节点页的“相机”一栏用它。

电源规则：
- `power` 按事件动手，不在任务里也一样：节点标签、厂商状态码、驱动进程一变就走一步，只靠时间或文件变的每 0.2 s 看一次。该上电就上电，驱动掉了就重启并记一次恢复；`estop`/`fault` 时不拉，一解除就收敛。驱动没拉起来隔 10 s、上电隔 15 s 再试，之后翻倍，最长 10 分钟；起来后 20 s 内又掉的算没拉起来。
- 驱动进程的退出由 pidfd 当场知道（厂商状态码要晚 0.8 s），等硬件在它之后又报了一次正常（30 Hz，约 0.1 s）才叫厂商启动：急停、断电导致的退出不会被拉。进程还在、状态码没了（卡住）的先停再启，厂商不会启动第二个。电机断电按 9 次状态码（0.3 s）里硬件一次没报判断，按次数数，本进程自己卡顿不算。ROS master 换了就原地重来。厂商启动驱动本身约 3 s、上电约 7.5 s，是厂商脚本和硬件的时间。
- 节点的变化经 `GET /api/v1/station/node-events`（按行的 JSON 流）当场推到控制台的场站页。
- 往下只在人调低期望时做一次：先扣下占着它的 Run 的认领、等设备层放掉会话，再停驱动（手臂缓缓下落），15 秒后下电。
- 任务用了机器人（设备层按 `bring_up`），期望就成 `ready`，直到有人在 RLark 上重设。要机器人保持下电，就在 RLark 上设 `off`：在厂商页面上下电会被恢复。
- 维护期间按租约临时降低，不改写期望。

Station 容器：机器人被一个 Run 占用时，带站点令牌向 `stationControlURL` 取这个 Run 的连接参数，起 Ray 节点和 env worker，经 `/run/fleet` 接设备层，期间写在用标记；占用换了或没了就退出。内存请求 2 GiB、上限 4 GiB（整个 Pod 的上限放得进节点规格给 Pod 的内存），`/dev/shm` 是 512 MiB 内存卷，Pod 停止给 60 s。

撤除：`profile` 设为 `removed`，等 `rlark.io/node-profile-state`、`s1u.rlark.io/orin-state`、`rlark.io/clock-state` 都是 `removed` 再卸载 Addon。

## 存储

- Gateway 的存储对象（类型 S3、`smb`、`hostpath`）按集群分发成 StorageClass：每个档位一个，`sc-<id>`、`sc-<id>-default`/`-read`/`-archive`（SMB 和节点目录只有 `sc-<id>`、`sc-<id>-read`）。S3 另有 `mount_endpoint`、`cluster_mount_endpoints`（按集群的挂载入口）、`prefix`、`vfs_cache_mode`、`mount_profile`、`mount_options`。
- 中继：节点目录存储也可以有 `cluster_mount_endpoints`，值是 `smb://<地址>/<共享名>`，外加共享的 `username`、`password`（更新时不填就保留）。这些集群不用节点目录驱动，而是拿到 rclone 的 SMB StorageClass（名字和档位不变、不限节点，并行分块读 `vfs-read-chunk-streams=16`，因为跨公网一次 SMB 读要一个往返），由有这个目录的集群里装的 `storage-relay` Addon 提供共享，账号是分发到那里的同一组（RLark 密钥对象）。节点目录可能在中继 Pod 之后才挂上（节点重启）或被重挂，那时容器绑到的是底下的空目录；Addon 的 `marker`（共享里必须有的文件）设了就有存活检查，文件不在就重启容器重新绑定。Job 照样按存储名挂，挂载点、子目录和有目录的集群一样。现网：`kpfs` 经金山云枢纽 `10-0-2-57` 的隧道地址 `10.254.240.2`（`marker` 为 `post_train/fleet/.fleet-root`）中继给机器人集群（管理机 5090 的推理）。
- 按名字引用：卷写 `csi.driver: storage.rlark.io`、`volumeAttributes: {storage: <名字>, profile: <可选>}`。Job 控制器按 Task 所在集群解析，解析不了时不建 Task，条件 `StorageAvailable=False`。存储视图是各集群命名空间里的 ConfigMap `<sc-id>-storage`，不含凭据。
- 改名不换 id 和 StorageClass。
- KS3 上未知长度的流在默认分片下最大约 48.8 GiB。
- 不带写缓存的挂载（归档档）里，一个文件在 `close` 里上传：不到 100 KiB 的一次 PutObject，更大的分片；`close` 返回成功即对象已在桶里、长度（和 CRC64）已核对。上传中可重试的失败（断连、超时、429/500/503，KS3 上还有 408）在插件里重发，次数是 `low-level-retries`（默认 10，间隔 10 ms 起翻倍到 2 s），重发都在 `close` 返回之前；用完仍失败，`close` 报 EIO、桶里没有这个对象。哪些失败算可重试由插件定，挂载参数只定次数。

## 镜像仓库

所有镜像按同一个名字、按摘要引用：`registry.rlark.internal:5443/<仓库>@sha256:<摘要>`。这个名字在每个场站解析到本站的仓库（SiteNetwork 场站的 `names`）。证书由站点 CA `rlark-registry-local` 签发；节点从安装包拿到这张 CA，之后由 `registry-trust` 维持。

| 仓库 | 谁从这里拉 | 存储 | 入口 |
|---|---|---|---|
| 数采场（管理机） | 机器人集群 | 节点卷 `/var/lib/rlark/site-registry`（loop ext4，200G） | `192.168.60.173:5443`（TLS，要账号）；管理机本机 `127.0.0.1:5443`（HTTP，不要账号） |
| 金山云（`10-0-2-57`） | 金山云集群；发布的镜像都存一份在这里 | KS3 `stardust` `/ks3-regular/post_train/rlark/registry` | `0.0.0.0:5443`；管理机经隧道 `https://10.0.2.57:5443` |
| Gateway 新建的场站 | 本场站 | 本机 `site-cache` 卷 | `role=cache`，回源 `origin.rlark.internal` |

- 每边只从自己的仓库拉。一个镜像两边都要，就按摘要各放一份（发布的 `images` 阶段和 `rlarkctl release copy` 做）。
- 拉取凭据：`ir-8be41d25ef634987` 发到机器人集群，`ir-667c8af90d294c2b` 发到金山云；仓库名都是 `registry.rlark.internal:5443`。集群 agent 按镜像前缀给任务和 Addon 的 Pod 注入；Station 的 Pod 用环境文件的 `station.pullSecret`。凭据变了，已就绪的 Pod 不换，要等它的任务或 Addon 下次变更；集群 agent 换 `--image` 也不换没变的任务的 Pod。例外是可能正等着新凭据或新镜像的，下次对账就用当前的：按节点放置的任务和 Addon 的 DaemonSet，要有 Pod 在就绪的节点上拉不到镜像（机器人关机、刚开机还在启动都不算）；其他任务和 Addon，有 Pod 没就绪就算。
- 引导镜像：`site-registry`、`site-registry-relay`、`registry-trust`、`registry-trust-kubectl` 在节点能拉镜像之前就要有，写在 `astribot/release/pinned.yaml` 的 `installer`，打进安装包，入网时导入并钉住。`site-registry` 的 `image`、`relayImage` 是各站点自己的取值，发布不写。它的 Deployment 是 `Recreate`，新 Pod 要从刚停掉的仓库拉：要换，先用一次性 RLark Job（钉在仓库节点，`imagePullPolicy: IfNotPresent`）把新镜像拉到那台节点并读回节点上有了，再 PUT Addon。
- 列表和详情不返回仓库密码；管理员 `GET /api/v1/image-registries/{id}/password` 读，记审计。控制台可浏览仓库（`--registry-browse-allowed-hosts` 放行的地址）。

## 机器人占用、服务账号、角色

- 角色：`user`、`operator`、`admin`。`operator` 能设机器人电源、强制释放占用。
- 占用：`PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-claim` `{holder, job, leaseSeconds}`（5–600 s）。空闲则授予，持有者再申请即续租，别人申请回 409 `ROBOT_CLAIM_BUSY`，当前持有者在 `details.current`。`?renew=true` 只续租，不授予。`DELETE ...?holder=` 释放，`?force=true&reason=` 由管理员或 operator 强制释放，回被放掉的占用。
- 占用只由释放或清扫结束：租期过了还没被清扫的仍属原持有者。Gateway 每 10 s 清扫；启动后和上游恢复后先等 1 分钟。机器人不数租期。
- 服务账号：`/api/v1/service-accounts`，有角色和租户，一个不过期的令牌，只存哈希；轮换或删除立即失效。令牌可以作为 Job 密钥下发。
- Job 密钥：`/api/v1/secrets`，按集群下发成 Job 命名空间里同名的 Secret，列表不返回值。

## Fleet 怎么用 RLark

| Fleet 要的 | RLark 接口 |
|---|---|
| 提交、停止 Run | 官方 Job 接口；停止是 `PATCH spec.suspended`；用服务账号（`operator`）的令牌 |
| 节点身份、地址、在线 | `GET /api/v1/site-nodes[/{node}]?cluster_id=&label=k=v`：`node_uid`、`phase`、`online`、`tunnel`、`rlark_node`、`boot_time`、`reboots`、`network.address`（别的节点找它用的地址）、`robot_id`、全部标签 |
| 用机器人 | 占用接口（上一节）；机器人上的 Station 容器读占用，向 `stationControlURL` 取连接参数 |
| 机器人电源、回位和停止（一次多台） | `PUT .../robots/power`、`POST .../robots/pose {action: home / stop}` |
| Run 里重启驱动或断电重启 | `POST .../nodes/{name}/robot-restart`（上一节“重启”），进度读节点的 `rlark.io/power` 的 `restart` |
| 工位停用、维修或解除 | `PUT .../nodes/{name}/station-mark`，网关记录原因、操作者和时间。标记同时释放既有认领，拒绝新的认领和续租，直到解除标记 |
| 数据、模型 | 按名字引用的存储 |
| 令牌、密钥 | Job 密钥 |
| 设备层、Station 的镜像 | `s1u-robot` 的 `deviceImage`（Fleet 的 `fleet/robot`），随 RLark 的发布上线 |

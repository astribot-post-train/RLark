# 新建集群和节点入网

## 新建集群

控制台“新建集群”（`POST /api/v1/cluster-provisions`）只填：场站名、第一台机器的 SSH（地址、账号、口令）、集群名（默认 `rlark-<场站>-gpu`）。Gateway 把这台机器做成新场站的第一台枢纽和新集群的控制面。记录是 kcp 里的 `ClusterProvision`（集群级，名字 = 集群名）。

| # | 阶段 | 做什么 | 读回 |
|---|---|---|---|
| 1 | `precheck` | SSH 登录并记下主机指纹；系统、内核、`modprobe wireguard`、没有 curl 时用 apt 装上（入网命令和安装包下载要用）、GPU、`/var/lib` 剩余、内网地址；节点名 = 主机名小写，不能重名 | 不满足的项写清楚并停下 |
| 2 | `bundle` | 从 Station API 取安装包流进 `/var/lib/rlark/bootstrap`；装 station-gateway；机器上生成 WireGuard 私钥 | 包的 sha256 一致 |
| 3 | `declare` | 写 SiteNetwork：名字 `cp.<集群>.rlark.internal`、新场站、这台枢纽（地址池里挑隧道地址，公网端点 `:51820`；端点是内网地址时只声明成 `Site`，并和同网段已有枢纽的场站互相 `reaches`；端点就是 SSH 地址时（路由器把端口转给它后面的机器），管理机所在的场站也和它互相 `reaches`，因为 Gateway 刚从管理机登录过这个地址）；从 10.200.0.0/16 起挑不冲突的 Pod / Service 网段 | `status.declared` 里有这台 |
| 4 | `control-plane` | `station-bootstrap control-plane`；空闲盘 ≥300G 时加节点卷 `site-cache` | 节点 Ready；Gateway 经隧道连上 `<隧道地址>:6443` |
| 5 | `agent` | 签 agent 证书和拉取凭据，装集群 agent，声明节点 agent，给发布建凭据 | Cluster Online |
| 6 | `station` | Station 成员登记（`apps/rlark/astribot/stationmember`） | station-agent-host 就绪，节点 Enrolled |
| 7 | `addons` | 有卡时打 `rlark.io/accelerator=nvidia`、写卡型 `rlark.io/gpu-model`（SSH 入网的 `gpu` 阶段也写）并装 `nvidia-gpu`；装 `registry-trust`、`csi-driver-rclone`；有 `site-cache` 卷时装 `site-registry role=cache`（`prewarm` 为空：发布里的预热清单是机器人站点的镜像，新站点按需拉取）并把本站的 `registry.rlark.internal` 指到本机；所有集群都有的 S3 存储加上新集群 | 每个 Addon Ready |
| 8 | `accept` | 提交一个小 Job（有卡跑 `nvidia-smi -L`，否则 `hostname`） | 日志里读到结果后删 Job |

- 第一台机器没有能连到的地址（只能上公网）时填 `node_name`，不填地址和口令：`precheck`、`bundle` 由机器上那一行命令自己做（记为 Skipped），`declare` 只声明场站、名字和网段（机器是叶子，由入网许可声明），`control-plane` 等机器：`POST .../{name}/code` 给出入网码（默认 2 小时，最长 7 天，重发则前一个作废），机器用它成为控制面，把 admin.conf、仓库 CA 和显卡型号交给 Station API（Secret `station-control-planes/control-plane-<集群>`），Gateway 在 `station` 阶段做完后删掉它。等的时候 Gateway 重启会接着等；码过期没人用则停在这一步，重试不要口令。这样建的集群不自动给存储（存储带着凭据），由管理员在控制台给。
- 口令只在请求体和内存里，不写对象、不进日志。1–6 阶段（`precheck` 到 `station`）要口令，从这些阶段重试要再填；只有 `addons`、`accept` 不要。
- 镜像和 Addon 取值只取发布记录 `rlark-system/rlark-release-current`，没有就拒绝。Addon 的版本装最新的：Gateway 的目录（内置的和 `RLARK_ADDON_CATALOG_DIR` 里的）比发布记录新就用目录的。
- 每个阶段都能重做：先看机器和对象已是什么样。`POST .../{name}/retry` 从停下的阶段接着做；Gateway 重启时在跑的记录标为 Failed，重试即可。
- `POST .../{name}/clear` `{password?, user?, machine_gone?}` 只回收能验证归属的资源；场站随之去掉时，其他场站 `reaches` 里的它也一起去掉（否则整份 SiteNetwork 失效）。Cluster 删除带原 UID 前置条件，同名实例替换或缺少原 Cluster UID 时返回 409。凭据和 SiteNetwork 声明也必须匹配原身份，场站节点登记和入网许可须另行核实处理。执行宿主机回退前校验操作标记及原生集群身份，无法确认时先由运维单独处理机器。
- 不是 Gateway 建的集群（如控制面用安装器直接装的机器人集群）用 `rlarkctl station register` 登记成员，`rlarkctl release credential` 给发布建凭据。

## 机器怎么入网

三种方式，控制台“场站节点 → 加入节点”都有：

页面选择目标集群和方式后，机器工作区占满内容宽度，并可按“全部 / 扫描发现 / 手动添加”筛选。扫描发现的机器可批量勾选；点“加入所选机器”先弹出口令弹窗，按 NodeClass 分组填写 x86 登录口令（留空使用已保存的机型凭据）和可选 sudo 口令，确认后先写机型凭据再提交入网。SSH 入网仍在进行或已经停住的记录作为“手动添加”出现，行内可打开对应的 SSH 记录；普通电脑/GPU 用“添加普通电脑/GPU”直接走 SSH，不需要先被扫描发现。入网操作作为独立区块跟踪批量、SSH 和入网码对应的阶段：宽屏时在右侧，窄屏时排在下方。机器列表只显示目标集群所在站点发现的机器；搜索和全选只作用于 Gateway 当前返回的机器；不可选机器会显示阻止原因，页面同时提供 SSH 入网和入网码的快捷入口。切换方式或离开页面不会中止已在控制面执行的操作。SSH 重试和清理仍通过对应的 SSH 入网记录完成。进入安装阶段后，中断记录的清理须使用原节点 UID；缺少 UID 返回 409 并保留记录。清理成功入网的历史记录会保留节点。

| 方式 | 谁登录机器 | 接口 |
|---|---|---|
| 勾选扫到的机器 | station-controller 用 NodeClass 的账号 | `POST /api/v1/station/machines/admit`；口令先录进 `PUT .../node-classes/{name}/access` |
| SSH 入网 | Gateway 用这次给的账号 | `POST /api/v1/station/node-joins`；阶段 precheck、bundle、declare、tunnel、install、node-ready、station、gpu，可重试、可清除 |
| 入网码 | 人在机器上粘一行命令 | `POST /api/v1/station/node-admissions`（也可 `astribot/station/hack/admit-node.sh CLUSTER NODE [label=value ...]`）；`/reissue` 重发，`/revoke` 作废 |

- 入网码加 `public: true`（控制台“机器在哪：只能上公网”）：机器不在任何场站的网络里、没有公网 IP，只要能向一个公网枢纽发 UDP 就能入网。发码时生成一把只给这个码用的隧道密钥：公钥存进 NodeAdmission（`spec.joinKey`），私钥只在那一行命令里。station-controller 给它一个自己的隧道地址（`status.joinAddress`），让它作为叶子在各枢纽上有效，到码过期，或用它的机器成为节点为止。命令先建立临时接口 `rlark-join`，经隧道获取并校验 Station API 的 CA，再由标准入网脚本从 Station API 断点续传安装包、校验 SHA-256 并兑换入网码；机器的正式密钥在本机生成。命令结束临时接口就删掉。要求 SiteNetwork 里至少一个有公网端点的枢纽 `relay: true`（控制台“扫描设置 → 网络状态与诊断 → 公网枢纽的转发”），场站可以用 `relay` 指定。
- 同一场站两台都经公网入网的机器，默认也绕公网枢纽互通。要让它们走局域网，给其中一台（如兼作编码机的控制面）声明局域网地址，在它入网之后做：路由器给它固定地址，本机防火墙放行 UDP 51820，再用 `rlarkctl network spec -o json` 取出 `nodes`，加一条后 `rlarkctl network set-spec` 写回：`{"clusterID": "<集群>", "nodeName": "<节点>", "role": "Leaf", "endpoints": [{"address": "<局域网地址>:51820", "scope": "Site"}]}`。地址要写明，不能留空：这种节点上报的是隧道地址。它不在这个地址上时，同场站的机器连不到它（到管理面不受影响），改地址或去掉这一条即可恢复。清除这个集群的创建记录之前先去掉这一条。
- 经公网枢纽转发的叶子只通枢纽一跳：它和另一个转发枢纽后面的叶子（如机器人）之间没有通路，`FullyConnected` 会列出来。
- 入网码只回答一次；NodeAdmission 只存它的 SHA-256，记发码人和时间。
- 命令先下载 Station API 的 CA 并核对摘要，再 `curl https://<Station API>/b/<码> | sudo sh`。机器在自带上联设备后面（NodeClass 的 `uplink.setup`，如机器人的 Orin）时，命令先 SSH 到那台设备放行。
- 扫到的机器：场站已保存 `discovery` 设置且管理员点击“开始扫描”后，本站已配置的 Hub在声明的 `ranges` 和枢纽自己接着的每个私有 IPv4 网段（如办公网 10.11.12.0/22、Wi-Fi，比 /22 大的只扫自己地址所在的 /22；不含公网、隧道、容器和集群网络）里找认得出的机器，报给 Station API，成为 `Machine`；它的转发口让管理面 SSH 过去（同样只到这些网段）。机器人插上枢纽所在的任何网都能被扫到，不用先把网段写进 `ranges`。在“场站节点 → 扫描设置”保存网段和管理面拨号源（`from`）。可在扫描设置或加入节点页面开始扫描，并查看 Hub 返回结果的进度。任务可在结束或 5 分钟超时后重试。
- 归谁：勾选入网的机器人默认归厂商（`holder: vendor`，节点标签 `rlark.io/robot-holder=vendor`）：只装上联、隧道和名字，不装 kubelet，不重启，不上电。厂商官方遥操作的 `cset shield` 独占全部 CPU，和 kubelet 不能同时在。控制台里它是一个节点，“已归还厂商”，隧道通就在线（station-controller 连它的 SSH 端口，替它写心跳和场站节点记录 NetworkEnrollment，场站节点、入网记录、WG 和链路都读它），不接任务；电源、重启、回位、占用的请求回 409。`holder: rlark` 装成完整节点（入口设备的主机密钥不换）。
- 接管和归还：控制台节点行的滑块（场站节点页和集群详情勾选后可批量），接口 `PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/robot-holder {"holder": "rlark"|"vendor"}`，写在 Machine 上，由 station-controller 执行。两边都不动电源和驱动，不重启。
  - 第一次接管（NodeOperation Join，`holder: rlark`）：`Idle`（插件的 `idle.sh`：读不到厂商状态码就停住并说明原因；官方遥操作程序开着就经厂商页面的接口停 VR 驱动和遥操作，10 秒内不退就发信号结束，开着哪些记在 `/var/lib/rlark/handover/teleoperation`；然后读出机器人现在是 off / powered / ready，写成期望电源，所以电源服务什么都不用动；直接按 `holder: rlark` 入网的新机器这时还没有管理面 Node，不写期望电源，和刚入网的机器人一样要的是 ready）→ 入网各阶段 → `Settle`（`settle.sh`：插件写好节点规格后重启一次 kubelet）→ 插件就绪 → 可调度，要几分钟。
  - 归还（NodeOperation Return）：`Preflight` → `Park`（`release.sh`：在用或被认领就停住；停 kubelet、容器和 containerd，删 kubepods 的 cpuset，`rlark-s1u-profile park` 把调度参数、调频、线程亲和还原；`release-entry.sh` 停掉 Orin 上的载荷，把厂商的相机文件（厂商后来换过的不动）和 `/etc/hosts` 还原、相机驱动按厂商的方式重启一次，人的登录公钥两台都留着；之后 `restore.sh` 把接管前开着的官方遥操作由机器上的 `rlark-teleoperation` 单元经厂商页面的接口再启动（先 VR 驱动、等它报状态、再遥操作））→ `Drain` → `DeleteNode` → `Hold`（归厂商，NodeAdmission 注解 `station.rlark.io/robot-kept`）。组件、镜像和 kubelet 身份留在机器上。Orin 的灯带脚本要到下次开机才会再跑。
  - 之后的接管：`Resume`（`idle.sh` 后 `resume.sh`：kubelet 带着期望电源的标签重新注册，先启动 containerd 和 kubelet 再设开机自启，并打印 `install-spec=`（机器上留着的安装包标签和站点设置摘要），记在 NodeOperation 的 `status.installSpec`）→ `VerifyNode` → `Declare`（归还时 Node 被删了，控制器用成员集群的凭证把这个值按 VerifyNode 找到的 Node UID 写成新 Node 的 `rlark.io/node-install-spec`、`-state`，不登录机器）→ `VerifyRLark` → 可调度。场站节点记录按 NodeAdmission 的归属从归厂商的机器人转给新 Node，不重新兑换。机器上的组件不在了就改回归厂商，再接管一次走完整安装。
  - 停住的再点一次就重来，也可以改回另一边。脚本在机型插件的 `bootstrap/handover/`，`idle.sh` 和 `restore.sh` 前面都先接上 `vendor.sh`（厂商页面的按钮和状态码）（插件是 NodeClass `uplink.setup.addon`）。
- 入网时机器和 Station API 的时钟差超过 4 分钟拒绝（归厂商的不查）；小于它的由 `s1u-robot` 的时钟容器调。
- 号：勾选入网时可以给每台机器一个号（0–999，机器人用 SN 的后三位），节点名、`robot-id` 按 NodeClass 的 `naming` 带这个号，Station 名就是这个号的三位数字（如 `336`）；`naming.nodeName` 写 `%03d` 时节点名也是 `336`。NodeClass 声明了 `naming.bodySerial`（S1U：`/etc/astribot_config/robot_param.yaml` 的 `serial_number`）时，扫到并登录后 RLark 自己读本体 SN，不填号就取 SN 后三位；读不到时问题是 `BodySerialUnreadable`，填号重新勾选。没有声明时不填取第一个空号。`naming.displayName`（如 `S1U-%03d`）是节点在控制台的显示名，人改过的不动；`naming` 用 `PUT /api/v1/station/node-classes/{name}/naming` 改。号被占时机器的问题是 `NumberTaken`，重新勾选换一个号；已有节点名的机器保留原来的号。
- 没有机型认得的机器（扫描设置开了“未分类 SSH 候选”）：勾选时选 NodeClass 就能作为机器人入网，可多选。勾选即认定扫到的主机密钥（`Machine.spec.admit.hostKeyFingerprint`），之后露出别的密钥不登录，问题是 `HostKeyChanged`，重新扫描核对后再勾选。已入网的机器“重新入网”也只认勾选时的密钥（或入网时换上的密钥），不认后来扫到的；密钥确实换了，重新入网会停在 `HostKeyChanged`，扫描、重新勾选（号留空）、再点重新入网。机器拒绝了口令后 RLark 不再登录它，到重新勾选为止（扫描见它换了地址会再试一次）；只有 ED25519 主机密钥的机器能这样入网。
- 勾选后停在机器自身问题上的（口令被拒、密钥变了、号被占、连不上、机型声明不全等），可以换机型或号重新勾选；`HubUnreachable`、`InspectFailed` 由 RLark 自己重试。`NodeClass.spec.discovery.hostKeyFingerprints` 因此可以不写。
- 入网操作栏里失败的记录点「清除记录」由 RLark 自己清掉，不用手工删：停住的批量入网或换手用 `rlarkctl machine withdraw <machine>`（`POST /api/v1/station/machines/{name}/withdraw`）撤回，先撤请求再删停住的 NodeOperation，已是节点的机器人仍是节点、照旧归属，之后照常接管、归还，还没入网的回到待加入；正在进行的拒绝（409）。扫描到的服务器走 SSH 入网，它的 SSH 入网记录还在时撤回被拒绝（409），用 `rlarkctl join clear` 清除，入网请求一起撤回。过期的入网码只清记录（`node-operations` 带 `record_only`）：集群里有这个节点（例如给在用的节点重发过入网码）就拒绝（409），不会移除它；没有这个节点、也没有 Machine 再指着这个名字时，入网许可连同它占的地址一起删掉；Machine 还指着的保留，Machine 靠它知道节点已移除。
- 不再要的机器（下线多日、换了身份要重新勾选入网的）用 `rlarkctl machine forget <machine>`（`DELETE /api/v1/station/machines/{name}`）从 RLark 忘掉，连同入网它的 NodeOperation 和 NodeJoin（新 Machine 的代数从 1 算，留着同名的 join 会被当成已用过）；已入网和正在入网的拒绝（正在入网和机器列表的 `joining` 一致：勾选后还没开始、`HubUnreachable`/`InspectFailed` 在重试的都算），先 `node remove` 或等入网停下。再被扫到就是新发现的机器，要重新勾选。
- SSH 入网的 `declare`：这个节点名已有一份站点节点记录（NetworkEnrollment），还在用（旧集群被删、节点没走移除；换了机器或还是这台都一样），先把旧记录标成 retired，否则 station-controller 把声明的隧道文档答给旧记录、`status.declared` 里没有新机器。新机器兑换入网码后接管这份记录。填了隧道公网端点的入网一律建隧道（不走直连）；`precheck` 在机器没有 curl 时用 apt 装上。
- RLark 自己的登录密钥（管理面 Secret `station-member-credentials/rlark-machine-login`，第一次用时生成）：建集群和 SSH 入网用口令登录后，把它的公钥加进机器 `root` 的 `authorized_keys`（sshd 默认允许 root 用密钥登录）。之后重试要登录机器的阶段可以不给口令，Gateway 用这把密钥以 root 登录，主机密钥仍须是记下的那把；登不上时提示带口令重试。给了口令的清除（建集群的；SSH 入网还没兑换入网码的，不管建没建隧道）把这把公钥从机器上删掉，没给口令时在步骤里说明它可能还在；其他清除和删除节点不删，机器要还给别人时手工删 `authorized_keys` 里以 `rlark-login` 结尾的那行。
- 机器上留着旧的 worker（`kubelet.conf`）时，隧道阶段先核对它：节点名（安装器的 `join.yaml`，没有就读 kubelet 客户端证书的 `system:node:<名字>`）要是这次的节点名，API 服务器要是这个集群的；CA 不同说明是同名集群删掉重建前的 worker，也认，接手隧道时 `kubeadm reset` 掉。
- 隧道阶段起隧道前，先删掉机器上旧成员留下的计算文档（`/run/station-network/config.json`、`/var/lib/station/wg/last-applied.json`），停掉在跑的 `rlark-station-gateway`、删掉留着的 `st-wg0`：station-gateway 优先用这两份旧文档，旧接口上的旧地址也不会被拿掉，否则 Station API 的回包发往旧地址。旧隧道文档是 NodeConfig，不含本机公钥，接手时由声明的文档替换，只核对它在查看之后没有变过。
- SSH 入网在机器上以 systemd 单元 `rlark-join` 运行，日志 `/var/log/rlark-join.log`；Gateway 断开不影响它。

## 安装器做什么

安装器是 `station-bootstrap`（`astribot/station/bootstrap/`）：拷安装包到 `/var/lib/rlark/bootstrap`，生成 WireGuard 私钥，向 Station API 兑换入网码，再交给 `install.sh` 在宿主机上执行：

1. 机器还留着已不存在的节点的安装时，先 `kubeadm reset`；还是别的集群的活节点就拒绝（先删那个节点，或用 `migrate-node.sh`）；是控制面就拒绝。
2. 建节点卷（`NODE_VOLUMES`，`/var/lib/rlark/volumes/<名>.img`，开机由 mount 单元挂载），装程序到 `/opt/rlark/bin`。
3. 隧道：主机服务 `rlark-station-gateway.service`，`station-gateway --await-peers` 等对端握手。站点名字随隧道写进 `/etc/hosts`。
4. 自己的 containerd（`containerd-fleet.service`，socket `/run/containerd-fleet/containerd.sock`；机器原有的 docker 不动），导入安装包里的镜像并钉住。
5. kubelet：读 `/etc/kubernetes/kubelet.conf.d` 的 drop-in，DNS 用 `/etc/rlark/station/resolv.conf`。
6. `kubeadm join` 到控制面的名字（不是地址），节点标签带 `station.rlark.io/network=host`；3 分钟内 Ready。
7. 节点注解 `rlark.io/node-install-spec`、`rlark.io/node-install-state`、`rlark.io/node-volumes`。

要注意的点：
- 普通工作节点安装前，`/var/lib` 所在文件系统在扣除新节点卷所需空间后需至少有 10% 可用。kubelet 和 containerd 都配置独立卷时，宿主文件系统需要能容纳这些卷。控制面安装仍要求 20%，运行时磁盘压力阈值由 kubelet 配置决定。
- kubelet ≥1.35 默认不在 cgroup v1 上启动。机器是 v1（机器人）时，安装器写 `90-rlark-cgroup-v1.conf`（`failCgroupV1: false`）并让 kubeadm 跳过 `SystemVerification`；原来由 `s1u-robot` 换到 v2 后删，现在机器人一直留在 v1它。
- kubeadm 预检忽略 `Swap`：机器的 swap 不动。
- 兑换入网码时 Station API 答 503 或 429，安装器打印原因并重试，满两分钟才退出；其余拒绝立即退出。
- 没给 `NODE_VOLUMES` 时，机器上还挂着的 kubelet 和 containerd 节点卷照旧使用，并写进节点注解。
- 加入失败的 `kubeadm join` 会当场 `reset`，下次可以直接重来。

控制面（`station-bootstrap control-plane`）：`CONTROL_PLANE_NAME`、`POD_SUBNET`、`SERVICE_SUBNET` 必填；端点是名字，etcd 听隧道地址；每天 etcd 快照到 `/var/backups/rlark-etcd`（留 14 份）；`WORKLOADS=yes` 时控制面也跑工作负载。`control-plane check` 只预检，`control-plane undo` 撤掉；`handover` 中途失败时用 `control-plane resume` 恢复；已经交出后带 `SUCCESSOR=<节点>` 再跑一次 `handover`，把最后的快照改给这台节点。用入网码建控制面时，预检通过、离开旧集群之后，才删掉旧成员留下的隧道文档和别的地址的 `st-wg0`；预检拒绝时隧道不动。控制面不知道机器自己网络的地址，所以机器可以换网络。

控制面的参数（环境变量）：

| 参数 | 含义（默认值） |
|---|---|
| `CONTROL_PLANE_NAME` | 必填：所有节点访问 API 用的名字 |
| `POD_SUBNET`、`SERVICE_SUBNET` | 必填：集群的 Pod 网段和 Service 网段 |
| `NODE_NAME` | 节点名（已有的节点名，否则主机名） |
| `TUNNEL_INTERFACE` | 隧道接口（`st-wg0`） |
| `TUNNEL_ADDRESS` | 用入网码建控制面时码给的地址，文档是 `bootstrap.json`；离开旧集群之后才删旧成员的隧道。不给就用机器现有的隧道 |
| `POD_MTU` | `1360` |
| `WORKLOADS` | `yes`：也跑集群的工作负载（新场站的第一台机器），不加控制面污点，下面两项按系统所需取默认值；否则只跑控制面 |
| `SYSTEM_RESERVED_MEMORY` | Kubernetes 不能占用的内存，单位 Gi 或 Mi（除控制面可用的 10 Gi 外全部；`WORKLOADS=yes` 时 16 Gi，小机器取八分之一） |
| `SYSTEM_RESERVED_CPU` | 同上，CPU 数（除 4 个外全部；`WORKLOADS=yes` 时 4 个，小机器取四分之一） |
| `ETCD_SNAPSHOT_DIR`、`ETCD_SNAPSHOT_KEEP` | 快照目录（`/var/backups/rlark-etcd`）和保留份数（`14`） |
| `NODE_VOLUMES` | 节点卷 `NAME=SIZE:PATH,...`，在装运行时之前建好 |
| `FROM_CONTROL_PLANE` | 把控制面交给这台节点的旧控制面的隧道地址，快照从它那里取 |
| `FROM_SNAPSHOT` | 另一个控制面的快照服务写的目录（`etcd-*.db` 和 `pki.tar`）：这台机器接替它 |

控制面随集群换机器（`move-control-plane.sh` 按这个顺序做）：
1. 旧机器：`control-plane handover`，带 `SUCCESSOR=<节点>`。停止写入，做最后一份快照，全部停下；快照和集群密钥只给这台节点的 kubelet。
2. 新机器（集群的工作节点）：`control-plane`，带 `FROM_CONTROL_PLANE=<旧机器的隧道地址>`。取快照接着跑；`SiteNetwork` 的 `spec.names` 把名字改到它的地址。
3. 节点在新控制面下都 Ready 之后，旧机器：`control-plane undo`。在这之前要退回：新机器 `undo`，把名字改回来，旧机器 `control-plane resume`。

## 运维脚本（`astribot/station/hack/`）

| 脚本 | 做什么 |
|---|---|
| `admit-node.sh` | 发入网码，打印机器上要执行的一行 |
| `migrate-node.sh` | 把节点从一个集群迁到另一个，不登录机器；保留运行时、镜像、WireGuard 密钥和隧道地址 |
| `move-control-plane.sh` | 把控制面交给集群里另一台节点（`handover`、`FROM_CONTROL_PLANE`）；接手的节点预检通过后才停旧控制面；是否也跑工作负载（`WORKLOADS`）照旧控制面节点的污点，留给系统的内存和 CPU 按新机器的大小取默认值，要别的值就给 `SYSTEM_RESERVED_MEMORY`、`SYSTEM_RESERVED_CPU`；`SiteNetwork` 的 `spec.names` 里要有控制面的名字 |
| `upgrade-cluster.sh` | 逐台升级 Kubernetes，镜像是发布构建的 `rlark/node-bootstrap:ci-<r7>-installer-live` |
| `e2e/` | 一次性的隔离演练环境（kind） |

## 删除节点

`POST /api/v1/station/node-operations` `{action: Remove, cluster_id, node_name, node_uid?}`，控制台节点页的“删除”。不登录机器。阶段：

`Preflight` → `PowerOff`（机器人先下电；被 Run 或会话占用时也照做，设备层先结束它的会话）→ `Drain`（按 PDB 排空，不看 `rlark.io/in-use`）→ `RemovePeer`（场站节点记录标 `retired`，全网去掉它的 WireGuard 对端，地址回池；去掉节点的 `station.rlark.io/network` 标签）→ `Reset`（kubelet 还在时，由放在它上面的 Pod 执行 `kubeadm reset`）→ `DeleteNode` → `VerifyRemoval`（确认管理面的节点没了之后删掉它的场站节点记录）。

- 不带 `node_uid`：删这个名字下的东西。集群里有这个 Node 就取它的 UID；没有就只把这个名字的场站节点记录标 `retired`、删没成节点的入网记录，集群不碰。
- 容器节点（`rlark.io/container-node=true`）没有自己的宿主机，不起 reset 的 Pod：等它的隧道断开、不再上报就继续删。
- 不上报的节点不会被 reset；下次入网时安装器清掉旧安装。
- 删除记录：`DELETE /api/v1/station/stations/{name}?cluster_id=`（控制台场站节点页的“删除记录”），`name` 是节点名。记录已 `retired`、`status.node.state` 是 `Conflict`、或节点不在上报（`status.node.state` 不是 `Bound`）且 RLark 里已没有这个名字的节点时删掉，否则回 409；读到之后记录又变了也回 409，重看一次再删。之后再上报的节点按新机器重新登记。

## 重新入网

| 情形 | RLark 做什么 |
|---|---|
| 一台机器兑换了一个码没成节点，又用另一个码入网 | 删掉第一条入网记录（同一把隧道公钥、从没 Joined），注解 `station.rlark.io/self-healed` 写明 |
| 节点没了（重装、手工 reset、删除），用入网码或 SSH 同名再入网，场站节点记录还是旧 Node UID 的或已 `retired` | 入网许可兑换得比记录最后一次上报晚：记录自动转给新的 Node（重启次数清零），写进 `self-healed` |
| 同一台机器没有新的入网许可就以新 Node UID 回来（Node 对象被删后 kubelet 重新注册、重装后用旧凭证重新加入；`systemUUID` 和记录一样） | 记录自动转给新的 Node（条件 `Replaced`、原因 `SameMachine`），不进 `Conflict` |
| 没有新的入网许可、`systemUUID` 也不同的同名新节点（换了一台机器） | 记录进 `Conflict`，入网被拒，消息里写怎么办；管理员在控制台删除这条记录（或 `rlarkctl station forget-conflict`），节点下一次上报按新机器重新登记 |
| 换密钥 | 删节点上的 `/var/lib/station/wg/private.key` 重启网关；同一条记录登记新公钥，各对端约 40 s 内换掉 |
| 只是离线 | 什么都不变，回来就能连 |

## 入网排障

- 入网记录（控制台“入网记录”或 NodeAdmission）的 `status.reason` 写停在哪一步：没回来取令牌 / 发了令牌但没有节点上报 / 节点上报了但场站节点记录还是旧节点的 / 隧道登记没过。兑换 20 分钟后标为 `stuck`。Redeemed 的行有“清掉重来”（按名字删除）。
- 机器上：入网码那一行的输出就是安装日志，失败时最后一行是 `FAILED: <原因>`；SSH 入网看 `/var/log/rlark-join.log`；迁移看 `/var/lib/rlark/bootstrap/install.log`。
- `no peer has answered through the tunnel`：`station-gateway --config /etc/rlark/station/bootstrap.json --status` 看握手；看对端的 UDP 51820 是否可达。
- `cannot resolve cp.<集群>.rlark.internal`：SiteNetwork 的 `names` 里没有它。
- `Station API is not reachable` / 时钟偏差：机器到 Station API 的 HTTPS 不通，或时钟差太多。
- 节点 Ready 但没入网：看 `station-agent-host` Pod 和 NetworkEnrollment 的 `status.phase`、`reason`。

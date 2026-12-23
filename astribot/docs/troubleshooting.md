# 排障

## 管理机

数采场的 5090 192.168.60.173（`ssh 5090`，用 sudo）。这里跑控制面、Station API 和 station-controller、站点仓库，它也是机器人集群 `rlark-robot-s1u-01` 的控制面节点 `server008`；构建和上线都在这里。

| 东西 | 路径 |
|---|---|
| 控制面 compose 和 env | `/home/server/rl/management/rlark.compose.yaml`、`/home/server/rl/management/control-plane.env`（发布写，不手改） |
| 组件身份 | `/home/server/rl/management/runtime/identity/<组件>/kubeconfig` |
| 发布用的身份 | `.../identity/rlark-release/kubeconfig`（`live.yaml` 的 `management.kubeconfig`） |
| kcp 管理员 | `/home/server/rl/management/runtime/kcp-admin.kubeconfig`（运维脚本默认的 `KCP`） |
| Addon 目录 | `/home/server/rl/management/addons` |
| 构建 | `/var/lib/rlark/release/builds/<名字>/`（`build.log`、各步 `*.log`、`rlark.tar`、`rlarkctl`） |
| 上线记录 | `/home/server/rl/management/release/runs/<时间>-<发布>.log`、`<时间>-before.json` |
| 安装器、Station API 的 CA | `/home/server/rl/management/station-bootstrap/<镜像引用>`（Station API 发给入网的机器）、`ca.crt` |
| Station API 的服务证书 | `/home/server/rl/management/runtime/station-api-tls/{tls.crt,tls.key}`，SAN 含 `10.254.240.1` 和 `192.168.60.173` |
| 站点仓库的卷 | `/var/lib/rlark/site-registry`（`findmnt` 应是 loop、ext4） |

不在文档里写任何口令和令牌；凭据在 RLark 的对象里，按名字引用。

## 日志在哪

| 看什么 | 怎么看 |
|---|---|
| 控制面 | 管理机上 `docker logs --since 1h rlark-gateway`（`rlark-server`、`rlark-controller-manager`、`rlark-ui` 同理） |
| Station API、controller | 管理机上 `docker logs --since 1h station-api`（`station-controller`）；就绪 `curl --cacert /home/server/rl/management/station-bootstrap/ca.crt https://192.168.60.173:18443/readyz`、`curl http://127.0.0.1:18081/readyz`，controller 的指标 `http://127.0.0.1:18080/metrics`、写的文档级别 `http://127.0.0.1:18080/document-level` |
| 集群 agent、节点 agent | `... --cluster <集群> -- -n rlark-system logs <Pod>` |
| 某台节点的 Station | `... -n station-system logs <station-agent-host-…> -c station-agent`（或 `-c gateway-program`） |
| 节点上的隧道 | 机器上 `journalctl -u rlark-station-gateway`；`station-gateway --config /etc/rlark/station/bootstrap.json --status`（接口、对端、最近握手） |
| 入网 | 见 [install-join.md](install-join.md) 的“入网排障” |
| 机器人 | `... --cluster rlark-robot-s1u-01 -- -n rlark-system logs <s1u-robot-…> -c power`（`tuner`、`orin`、`device`、`station`）；节点标签和注解（[architecture.md](architecture.md) 的 s1u-robot 接口表） |
| Addon | kcp 里 Addon 对象的 status；集群里的 `addon-rendered-<名字>` |
| 审计 | Gateway 日志里 `audit` 的行（占用、电源、入网、仓库口令） |

## 看成员集群

只读：`rlarkctl release kubectl -e environments/live.yaml --cluster <集群> -- <kubectl 参数>`（在管理机的 `astribot/release/` 下）。用集群里的只读账号，读不了 Secret。

要在集群里做事，用 RLark 的对象（Job、Addon、Cluster 的声明），不直接 `kubectl apply`。

## 已知故障

| 现象 | 原因 | 修法 |
|---|---|---|
| 管理机节点 `DiskPressure`，kubelet 驱逐 Pod、回收没在用的镜像；上线停在 `nodes-unpressured` | 管理机根盘被构建和镜像占满（BuildKit 缓存 `/var/lib/rlark/release/buildkit`、旧构建目录、docker 镜像） | 删旧的 `/var/lib/rlark/release/builds/<名字>`、BuildKit 缓存、不用的 docker 镜像，让盘回到 85% 以下；手工导入的镜像被回收的要重新导入；然后再执行同一条 `apply` |
| Go 程序在某些机器上 OOMKilled，内存是平时的几倍 | 机器的透明大页是 `always`（百度的 GPU 镜像），Go 碰到的每块内存都成了 2 MB 页 | `station-gateway` 启动时为自己关掉透明大页（`thp.go`）。别的 Go 程序遇到同样的事照此处理，不调大内存上限 |
| 只换了 gateway 之后控制台 `/api` 全是 502 | 控制台的 nginx 启动时解析了 gateway 容器的地址 | 发布换一个服务时会重启依赖它的服务；手工换的要 `docker restart rlark-ui` |
| 机器人 Pod 里解析不到刚加进 SiteNetwork 的名字 | 容器的 `/etc/hosts` 是它启动时宿主机那份的拷贝 | 先确认名字已在每台机器人宿主机的 `/etc/hosts`，再重建用它的 Pod（或随 Addon 升级重建） |
| 某集群没有节点 agent，节点显示不在线 | 节点 agent 没在 Cluster 上声明，或节点没有 `rlark.io/enabled=true` | `PUT /api/v1/clusters/{id}/node-agents`；给节点打标签。不手建 DaemonSet |
| Addon `Failed`：`version … has not been published to this cluster` | 集群管理命名空间里没有 `addon-package-<名字>-<版本>` | 经 Gateway 装或更新这个 Addon（会先发布包）；上线时用和发布同一提交编译的 `rlarkctl` |
| Gateway 回 409，说 Addon 版本内容不同 | 改了 Addon 目录的文件没升版本 | 升 `addon.yaml` 的 `version` |
| 上线停在某阶段，说有别的 Pod 被重建 | 阶段只允许它声明的 Pod 重建；旁边原有的任务或 DaemonSet 换了 Pod（阶段中新提交的任务不算） | 确认是无关的 Pod，再执行同一条命令 |
| 上线停在 `controller` 前，`gateways-understand` 不成立 | 这次的 `DocumentLevel` 比现网 controller 的高，而有网关还没报到新文档级别（没换上新镜像、节点离线）；级别没升时这一关直接通过。现网 controller 没在运行或版本太旧、不报级别时，也按升级别检查（日志写明） | 看那台的 `station-agent-host`；离线的节点上线后会换。现网级别用 `curl http://127.0.0.1:18080/document-level` 看；它不报、而级别其实没变时，按快速上线单独换 station-controller，再执行同一条命令 |
| 节点 `x509: certificate signed by unknown authority` 拉镜像 | 节点上 kubelet 用的 containerd 没有仓库 CA | 看节点注解 `rlark.io/registry-trust.state` 和 `certs.d/registry.rlark.internal:5443/` |
| 拉镜像时解析不到 `registry.rlark.internal` | 节点 `/etc/hosts` 没有这一行 | 看 SiteNetwork 本场站的 `names` 和该节点的网关 |
| 不带账号访问仓库回 401 | 正常 | 管理机本机 `127.0.0.1:5443` 不要账号 |
| 厂商页面的模型双手垂着不跟机器人动，约两分钟后报“网络已断联”，刷新又好一会 | 开的是 `http://<隧道地址>:5141/`，厂商脚本连的是只有机器人自己网里才有的 `192.168.0.10:5143` | 从控制台节点页的“厂商页面”开（`http://<控制台地址>:5141/<隧道地址>/`） |
| 机器人在厂商页面上下电后又自己上电 | 期望还是 `ready` | 在 RLark 上把期望设成 `off` |
| 机器人不接会话，回 409 `maintenance: …` | tuner 在做维护（重启、换载荷） | 等它做完；原因在注解 `rlark.io/maintenance` |
| Orin 停下不动，`s1u.rlark.io/orin-state` 说主机密钥变了 | Orin 重装过 | 人核对后把注解 `s1u.rlark.io/orin-host-key-confirm` 设成新指纹 |
| rclone 卷 close 报 EIO，或改名覆盖失败 | 没用 KS3 补丁版的 rclone | `csi-driver-rclone` 的 `rcloneImage` 用 `pinned.yaml` 里的 `csi-rclone` |
| 不带写缓存的 rclone 卷偶发 close 报 EIO | 上传失败且重发用完，或这种失败插件不重发。节点插件日志里 `WriteFileHandle.New Rcat failed: …` 一行是原因（11-27：KS3 的 408 `Request Timeout`，`v0.2.0-ks3.4` 起重发） | 看 `csi-driver-rclone-node-<节点>` 的日志；是该重发而没重发的错误，改 `astribot/csi-rclone-ks3` 的补丁，不是加挂载参数 |
| 节点重启后 `OnDelete` 的 Addon Pod（如 `csi-driver-rclone-node`）一直 `ImagePullBackOff`，拉的是旧仓库地址 | Pod 还是旧模板的，节点重启时丢了镜像，旧地址已经不在 | 集群 agent 会自己换掉它（一个容器都没在跑、又拉不到镜像时）；还有容器在跑的不动 |
| Pod 停在 Terminating，卷卸不掉 | 写缓存里还有文件没写回远端，插件不肯卸（`v0.2.0-ks3.5` 起；以前约 30 秒后照卸，没写回的就丢了） | 节点插件日志里 `N files not written back to … yet` 的 N 在减少就等着；不减少看同一日志里的 `failed to upload`，修好远端（空间、权限、网络）后自己会写完。急着放掉 Pod 可以强制删除它（`--grace-period=0 --force`），插件照样继续写回；不要重启或替换插件 Pod，缓存会丢 |
| 用 rclone 卷的进程不再应答、`kill -9` 也杀不掉，线程是 D 状态，栈停在 `fuse_open` → `folio_wait_bit_common`，Pod 停在 Terminating | 插件有读请求永远不返回：文件正被读时在远端被替换、删除或变短（`v0.2.0-ks3.6` 起修好，这种读会报错）。12-23 是大模型每 0.5 秒改名覆盖一次的 `live.json` | 换 `v0.2.0-ks3.6`。旧插件上：确认写缓存里没有没写回的文件后，在节点上往 `/sys/fs/fuse/connections/<挂载的设备号>/abort` 写 1，只断这一个挂载，Pod 随即退出 |
| 经转发枢纽的叶子之间不通 | 枢纽主机的 `FORWARD` 策略是 `DROP`（docker 设的），网关只为 `forward` 的网段改防火墙 | 在转发枢纽上放行 `st-wg0`→`st-wg0` 的转发（RLark 还没有声明式的做法，这是给 RLark 的要求） |
| 加入节点页“未加入的机器”是空的，机器人删掉后回不来 | 场地的发现 Hub 不在机器人所在网段（看 Machine 的 `status.entry.lastSeen` 停在哪天；Hub 本机 `ip -br addr` 有没有机器人网段的地址） | 把一台 Hub 接回机器人网段（或让机器人网段里的机器当 Hub）；Hub 没扫到入口时删除对话框会先警告 |
| 某台云上节点连不上另一场站通告的网段（SMB 存储报 `dial tcp <地址>:445: operation was canceled`），另一台能 | 通告这个网段的节点不替它转发：`advertise` 没写 `forward: true`，或那台的网关还不认得级别 3 的文档 | SiteNetwork 里给这条 `advertise` 加 `forward: true`；看通告节点的文档有没有 `forwards`、源里有没有这台的隧道地址，它的网关日志有没有 `reconcile failed` |
| 网关停在某条路由上不协调 | 自己接口上有文档里没有、带协议号 242 的路由 | 只有还没有这一版的旧网关、又没带 `--prune-routes` 时才会这样（现在总是删掉自己多出来的路由）；手删那条路由，换上新网关 |

## 相机

先看节点标签 `rlark.io/camera-state` 和注解 `rlark.io/cameras`（每路的 `state`、`fps`、`age_seconds`、恢复到第几步、上一步做了什么、`stuck` 时的 `diagnosis`、USB 位置 `usb` 和接线建议 `usb_advice`），节点事件 `CameraDriverRestart`、`CameraUsbReset`、`CameraStuck`、`CameraBack`，再在控制台站点节点页的“相机”里看画面。相机的状态只看话题本身；厂商的 `/astribot_error_code/multi_error_code` 只留数组的最后一个元素，会漏报，不能用来判断相机。

| 现象 | 原因 | 修法 |
|---|---|---|
| `s1u_observer`（s1u-01，没有腕部相机）的厂商页面一直报 14120003、14120004 | 厂商驱动总按 5 路相机启动（`camera_config.yaml` 的 `camera_config_list`，各台相同），没有腕部相机就一直报；改这个文件关不掉（试过、已还原） | 误报，不处理；我们只看本机体有的视角（`bodies.json`） |
| s1u-01 的 `head_stereo` 只有约 5 帧每秒 | 厂商进程里的问题：内核侧 30 帧、0 错误 | 我们不用这一路；已作为厂商问题记下 |
| 头部相机没画面，驱动重启也不回来（s1u_01 11-13 22:40） | Femto Bolt（`head_rgbd`，经 libusb/usbfs 打开）卡在 Orbbec SDK 里：libusb 控制传输失败、取帧超时 | 相机容器自动按阶梯做：重启驱动三次后请 `orin` 按序列号 USB 复位这一路，再重启驱动；仍不行是 `stuck`，要人给机器人断电。`stuck` 后只在机器人没人用时每小时重启一次驱动，别的相机照常走自己的阶梯；只回来一会儿又卡住的，接着往上走，不从头来。USB 复位没做成（事件 `CameraUsbReset` 是 Warning，写着 ssh 或 orin 容器的错）不算一步，过一会儿再请 |
| 头部相机 USB 复位后几十秒到几分钟又停，`stuck` 写“疑似硬件”（s1u-03 11-21） | Femto Bolt 的彩色流无声地停了，深度仍是 30 帧（诊断写“Orbbec SDK：彩色停了…深度仍在”）；厂商驱动只发成对的彩色+深度，头部话题全停；内核没有 USB 错误 | 断电重启机器人；常犯就按原因里的次序查：相机端 USB-C 线、头部 hub 的 3 口、hub 到 Orin 的线（两端）、相机，再查它的 DC 电源；仍犯就和别台对调相机找是相机还是线。改接到别的 USB 口后相机容器自己解除 `stuck`、从阶梯开头重来（事件 `CameraBack` 写着新旧路径）；插回原口的，在控制台按“重启”（整机重启，没人用时才做）或断电再开，相机容器随 ROS master 重启从头开始。控制台的启动/关闭驱动只管 `astribot_driver`，不重启 ROS master 和相机驱动，不解除 `stuck`。11-21 一天里每小时整套重来一次，头部每次回来几十秒到半小时，所有相机跟着断帧 89 次；现在 `stuck` 后只在没人用时每小时重启一次驱动 |
| 画面正常，`camera-state` 却是 `degraded`，头部写“数据流近一小时因 USB 错误停了 N 次” | 头部的 USB 链路有误码；流每次停了都由 `uvckeep.so` 自动接回（每次丢几帧，深度有一帧大半是空的），Orin 上 `/tmp/uvckeep.log` 每次一行 | 不影响进 Run；有空时断电按建议里的次序查：相机端 USB-C 线、头部 hub 的 3 口、hub 到 Orin 的线、相机 |
| 腕部相机时好时坏（每次断几秒到二十秒），`stuck` 写“头部相机与 … 接在同一个 USB 根口” | 头部的深度帧突发占满它所在的 USB 3 根口，挤掉同一根口上腕部的帧；线和相机都是好的，内核没有错误 | 断电后按原因里写的对调两个插头：头部 hub 单独一个根口，躯干和两个腕部在另一个。接线变了自己解除 `stuck` |
| `stuck` 写“相机在 USB … 有连接但不应答” | USB 3 链路能连上但传不了数据（内核反复报 `device descriptor read/8, error -71`） | 整机重启和电机断电都没用，修复流程直接呼叫：先断整机总电再上电（可能只管用几分钟到几天），再依次重插或更换 USB-C 线、换 hub 口、换相机 |
| 所有相机同时约 25 s 没画面 | 相机驱动被重启（只能整个重启，所有相机一起） | 看事件 `CameraDriverRestart` 是谁、为什么 |
| `stuck` 写“Orin 的 USB 上没有这路相机…USB 复位没做”，事件 `CameraUsbReset` 说 `no USB device of …` | Orin 上 `/etc/config/camera_info.json` 的序列号对不上总线上的设备（换过相机，或相机掉线了） | 断电重启机器人；仍不对就核对这个文件（厂商的 `camera_serial_generator.py` 按 `lsusb` 生成它，Femto Bolt 记为 `head_rgbd`、Gemini 335 记为 `torso_rgbd`） |

## 仓库里删镜像

- 只删按摘要列出、核对过没在用的：各集群的 Pod 和工作负载、Addon 取值、RLark Job、发布文件、回退记录、`pinned.yaml` 都没有引用。
- `registry garbage-collect` 不带 `--delete-untagged`，执行期间停掉所有推送。
- 金山云那份在金山云起一个一次性 RLark Job 来删（钉在 `10-0-2-57`，仓库程序只听 `127.0.0.1`）。删除不可逆。

# rlark-container-node：没有 kubelet 的节点

[English](container-node.md)

## 是什么

`container-node`（`apps/rlark/astribot/cmd/container-node`，包 `apps/rlark/astribot/containernode`）是一个 Go 程序。一台跑不了 kubelet 的机器靠它成为 RLark 成员集群的节点。它做这些事：

- 跑场站隧道（`station-gateway`），做法和入网机器上的 `rlark-station-gateway.service` 单元一样；
- 兑换 RLark 入网码，再引导出 kubelet 的客户端凭证，和 `station-bootstrap`、`kubeadm join` 做的一样；
- 注册 Kubernetes Node，上报状态，续租 Lease；
- 把绑到本节点的 Pod 作为 `proot` 下的进程运行，每个容器有自己的根目录；
- 提供 kubelet API，供 `kubectl logs`、`kubectl exec` 和指标使用。

## 为什么

金山云星流上的 GPU 是以容器给的，不是整台机器。这种容器以 root 运行，有 `NET_ADMIN` 和 `IPC_LOCK`，能用 `/dev/net/tun`、WireGuard 和 `ptrace`。但它没有 `SYS_ADMIN`，不能挂载，cgroup v2 只读，也没有自己的 PID 和挂载命名空间。containerd 和 kubelet 都离不开这些，所以这种容器做不了普通节点。

Fleet 和 RLark 仍然要像对其他节点一样经集群往它上面派活：同样的 Job、Pod、DaemonSet、日志和 exec。`container-node` 在这种容器允许的范围内顶替 kubelet。

## 节点怎么入网

它入网的方式，和一台只能经隧道到达 Station API 的入网机器一样（`astribot/station/bootstrap/tunnel.sh`）。

1. **准备状态目录。** 状态目录放在共享存储上，换机器后还在；设成 0700，因为里面有节点的 WireGuard 和 kubelet 私钥。在金山云放 KPFS，不放 KS3（KS3 的挂载把每个文件都显示成 775）。KPFS 只对非 root 用户执行这个权限；星流的任务都以 root 运行，挂了同一份 KPFS 的任务照样能读。私钥曾在别处可读的，要换新钥（见[换钥](#换钥)）。把 station-bootstrap 安装包里的 `station-gateway` 程序放到 `<state>/bin/station-gateway`；此后由 `station-agent-host` DaemonSet 的网关保管器在那里保持它最新。在机器上用 `astribot/container-node/proot/build.sh <state>/bin/proot` 编出我们的 proot，并在 `proot` 里写这个路径（见 [proot](#proot)；它只依赖 `libtalloc2`），并装好 `iptables`（网关用 `iptables` 维护规则；没有它隧道能通，但不会写名字和就绪文件）。
2. **写配置文件**（见下面的配置说明），放在状态目录旁边。
3. **生成密钥并打印公钥：**

   ```bash
   container-node public-key --config <文件>
   ```

4. **在 SiteNetwork 里声明节点**（`rlarkctl network spec -o json`，修改后 `rlarkctl network set-spec -f spec.json`）。
   - 在 `spec.nodes` 加一项，写上 `clusterID`、`nodeName`、`publicKey` 和固定的隧道 `address`，角色是 Leaf。
   - 容器没有公网地址，要拨一个枢纽，所以至少要有一个带公网端点的金山云枢纽打开 `relay: true`（`rlarkctl network relay <集群> <枢纽> on`）。
   - 场站还有别的转发枢纽时，把场站的 `relay` 指向它。
5. **放声明文档。** 把 SiteNetwork `status.declared[]` 里该节点的 `config` 放到 `<state>/station/bootstrap.json`。机器上的 `/etc/rlark/station` 链接到 `<state>/station`。
6. **发入网码：** `rlarkctl admission issue --cluster-id <集群> --node-name <节点> --category Server --out code.json`。
   - 把 `code` 填进 `admissionCode`。
   - 把 `command` 里用 `sha256sum` 核对的 CA 摘要填进 `stationAPICAHash`。
7. **运行一条命令**，并让它一直跑着（用平台的启动命令，或一个守护进程）：

   ```bash
   container-node --config <文件>
   ```

   会重启、又不能设启动命令的机器（星流开发任务），把 `astribot/container-node/start.sh` 放在各节点状态目录的上一级，旁边的 `debs/` 放 `libtalloc2`、`iptables` 和它们的依赖。每次开机后只跑 `bash <上一级目录>/start.sh <节点>`：装包、建保活用的 Python、启动程序，都用共享存储上的文件，不联网，也不必另存镜像；已在运行时什么都不做。

程序启动时依次做这些：

1. 把 `/var/lib/station/wg`、`/etc/rlark/station`、`/opt/rlark/bin` 和网关单元的 drop-in 目录链接到状态目录；
2. 杀掉上一次运行留下的进程；
3. 启动隧道，等 `tunnelInterface` 上出现地址；
4. 经隧道兑换入网码，把答复存进 `<state>/join.json`。节点拿到客户端证书之前，每次启动都重新兑换：入网令牌只有 30 分钟有效期，Station API 会给同一个公钥发新令牌。拿到证书后就不再需要码。Station API 答 202、503、429 时等待重试，其他答复都算拒绝；
5. 读 `kube-public/cluster-info`（只能有一个集群），只信任公钥摘要和答复一致的那一张 CA 证书，用于连 API server 和校验 kubelet API 的客户端证书；
6. 通过 CSR 申请客户端证书（签发者 `kubernetes.io/kube-apiserver-client-kubelet`，`system:node:<节点>`），并用 client-go 的证书管理器轮换；
7. 开始运行节点。

节点带入网机器的标签 `station.rlark.io/network=host`。因此 `station-agent-host` DaemonSet 会落到它上面，像对其他节点一样把它登记到 Station API。节点还带 `rlark.io/container-node=true`：经 `nsenter -t 1` 改宿主机的 DaemonSet（`node-ssh-keys`）避开它，容器没有自己的宿主机。

### 换钥

先停节点，删掉 `<state>/wg/private.key`、`<state>/join.json` 和 `<state>/pki/`；重做第 3 步，把新公钥写进该节点在 SiteNetwork 里的条目，再做第 5、6 步（旧接入码已用掉），然后启动。节点会重新申请客户端证书。Kubernetes 的客户端证书吊销不了：旧证书在过期前仍然有效，只是 Node 授权器把它限制在这个节点自己的对象上。

已登记（NetworkEnrollment）的节点也这样换：SiteNetwork 条目里的公钥优先于它登记时的公钥，改了 SiteNetwork 枢纽就换用新公钥，节点从这时起到用新钥启动前不在隧道里。

## 和物理节点一样的部分

- **Node 对象：**
  - 标签和污点：来自入网答复，和 kubelet 的 `--node-labels` 一样只在创建 Node 时写入。之后别人改的都保留，例如去掉 `rlark.io/enabled` 来停止纳管。状态以 server-side apply 写入，字段管理者是 `rlark-container-node`；
  - 地址：InternalIP 是隧道地址；
  - 容量：`cpu`、`memory`、`ephemeral-storage`、`pods`、`nvidia.com/gpu`、`rdma/hca`；
  - 状况、`nodeInfo` 和 kubelet 端口；
  - 每 10 秒续一次 Lease，先于状态、不受状态影响；每轮的 API 调用 10 秒后结束。
- **Pod：**
  - **容器：**
    - 先跑 init 容器，再跑普通容器；
    - 支持镜像的 `ENTRYPOINT`/`CMD`/`Env`/`WorkingDir`/`User` 和 `$(VAR)` 展开；
    - 环境变量可以来自值、字段、Secret 和 ConfigMap，也支持 `envFrom`。
  - **卷：**
    - emptyDir：Memory 介质的放在 `memoryDirectory`；
    - secret、configMap、downwardAPI 和 projected：包括绑定的服务账号令牌，令牌在有效期过去 80% 时续期；这些卷原子写入，每 60 秒刷新一次；
    - hostPath：未定类型、来源不存在的，和 containerd 一样建成目录；
    - PVC 和临时卷，经 `storageClasses` 映射；
    - subPath。
  - **生命周期：**
    - 重启策略，带 CrashLoopBackOff：10 秒起翻倍，最长 5 分钟，连续运行 10 分钟后重置；
    - 启动、存活、就绪探针（exec、httpGet、tcpSocket）；exec 探针或 preStop 的命令一结束就算结束，命令留下的进程随之结束；超时的连同整个进程组一起杀掉；
    - preStop 和优雅终止期；
    - 标准的容器原因、Pod 状况和阶段，以及事件。
  - **删除：** 和 kubelet 一样，先停掉、清理，写入最终状态（所有容器都以 0 退出为 Succeeded，否则为 Failed，容器状态为 Terminated），再以宽限期 0 和 UID 前置条件删除 Pod。带 podFailurePolicy 的 Job 只有在阶段已是终态时才放开它的 Pod。
- **挂载点：** 容器启动前在它的根目录里建好每个绑定的挂载点，镜像里的符号链接在根目录内解析，和 runc 一样。根目录也在容器里按它在主机上的路径绑定一份：proot 不翻译 `/proc/self/maps`，程序会按那里的库路径再打开（vLLM 就这样找 `libcudart`）。
- **镜像：**
  - 用 `imagePullSecrets` 和镜像仓库的 CA 从仓库拉取；
  - 从索引里选 linux/amd64；
  - 按摘要校验，按摘要缓存在 `<work>/images`；
  - 要同一镜像的 Pod 共用一次下载，发起下载的 Pod 被删了下载也继续。
- **日志：**
  - CRI 格式，放在 `<work>/pods/<uid>/logs/<容器>/<重启次数>.log`；
  - `kubectl logs` 支持 `--previous`、`--tail`、`--since`、`--timestamps`、`--limit-bytes` 和 `-f`；
  - 容器里 `>> /proc/1/fd/1` 会写进它的日志。
  - 日志到 50 MiB 轮转一次，留一个旧文件（`<restart>.log.1`）；只保留本次和上一次运行的日志。`kubectl logs` 和 kubelet 一样只读当前文件。
- **GPU：** 和 NVIDIA 容器运行时一样，每个容器只看到分给它的 GPU（从 0 编号），以及驱动的库和工具；也像它的 update-ldcache 钩子，容器启动前在它的根目录里跑一次 `ldconfig`，驱动的库就在链接器缓存里。
- **kubelet API：**
  - 提供 `/healthz`、`/containerLogs`、`/exec`（SPDY，`v4.channel.k8s.io`，支持 tty）和 `/stats/summary`；
  - 调用方必须出示集群 CA 签发的客户端证书，身份必须是 API server（`kube-apiserver-kubelet-client`）或管理员组。

## 不一样的部分

- **没有 PID 隔离。** 所有容器共用机器的 PID 空间，能互相看到进程，所以一个节点只放一个 Run 的 Pod。容器的进程靠环境变量 `RLARK_CONTAINER_NODE_ID`、proot 命令行里的根目录和进程的 `TracerPid`（没有 CAP_SYS_PTRACE 时读不到别的用户的容器的环境变量），以及进程组找到。一个进程如果既清掉了环境变量、又离开了进程组，代理就停不掉它。
- **没有资源限制。** 没有 cgroup，CPU 和内存的 request、limit 只用于调度。可分配量等于容量；MemoryPressure 和 PIDPressure 永远是 False。
- **没有 Pod 网络。** 所有 Pod 用主机网络，Pod IP 就是节点的隧道地址，同一节点上不同 Pod 的端口不能冲突。
- **主机没有 RDMA 就没有 RDMA。** `rdma/hca` 按配置上报。`rdma.available` 为 false 时，申请了 `rdma/hca` 的容器会得到 `NCCL_NET=Socket`，网卡用 `rdma.socketInterface`，它的 `NCCL_IB_*` 变量会被去掉。
- **readOnly 挂载不生效。** `readOnlyRootFilesystem` 和 fsGroup 属主也都不生效。
- **有些 DaemonSet 由节点自己提供。** `provided` 里列出的 DaemonSet（CNI、kube-proxy、设备插件、CSI 节点插件），它们的 Pod 上报为 Running、Ready，但从不启动（删除时容器报为 Completed）：它们的活由节点自己做，或者这里不需要。其他 DaemonSet 的 Pod（`rlark-agent-node`、`station-agent-host`、`registry-trust`）真的运行。
- **容器每次运行都从镜像根目录的一份新拷贝开始。** 上一次运行写的文件，下一次就没有了。
- **不支持：**
  - postStart 钩子、`subPathExpr`；
  - gRPC 探针（总是通过）；
  - readiness gate、qosClass；
  - `/stats/summary` 里的按 Pod 统计；
  - WebSocket exec、attach 和 port-forward。
- **exec 会话会等命令留下的进程。** proot 要等它跟踪的进程全部结束才退出，所以 `kubectl exec <pod> -- sh -c "server & exit 3"` 要到 `server` 结束才返回，返回的是最后一个进程的退出码。
- **镜像缓存按 kubelet 的规则腾空间。** 每五分钟看一次：磁盘用到 85% 就从最久没用的删起，直到 80%，本节点有容器在用的镜像不删。
- **代理不是子进程收割者（subreaper）。** 容器里成为孤儿的进程由机器的 PID 1 收割。如果 `container-node` 本身就是 PID 1，要放在 `tini` 这样的 init 下运行。

## 配置说明

一个 YAML 文件，严格解析（未知字段报错）。

| 字段 | 默认值 | 含义 |
|---|---|---|
| `nodeName` | 必填 | Node 名，和声明、入网时一致。 |
| `clusterID` | 必填 | 成员集群。 |
| `stateDirectory` | 必填 | 共享存储，换机器后保留：WireGuard 密钥、`station/` 文档、`bin/station-gateway`、网关 drop-in（`unit.d/`）、`join.json`、`pki/`（kubelet 客户端和服务证书）、`system-uuid`、`gpus.json`。 |
| `workDirectory` | `/var/lib/rlark-container-node` | 本地盘：镜像缓存、容器根目录、日志、emptyDir。 |
| `memoryDirectory` | `/dev/shm/rcn` | Memory 介质的 emptyDir，放在 `<memoryDirectory>/<Pod UID 前 8 位>/<卷名>`。要短：翻译后超过 108 字节的 Unix 套接字路径，proot 每个实例只放到一个文件里，第二个会顶掉第一个（Ray 在 `/dev/shm` 下建 raylet 和对象存储两个套接字）。 |
| `stationAPI` | 必填 | 经隧道访问的 Station API，例如 `https://10.254.240.1:18443`。 |
| `admissionCode` | | 入网码。节点拿到客户端证书（`<state>/pki/kubelet-client-current.pem`）之前要保留，之后可以删掉。 |
| `stationAPICAHash` | | Station API CA 证书的 sha256，写成十六进制或 `sha256:<hex>`。 |
| `kubeletPort` | `10250` | kubelet API 端口。 |
| `kubeletVersion` | 必填 | 写进 `nodeInfo`，用集群的版本。 |
| `proot` | `proot` | proot 程序；容器运行它在 `workDirectory` 里的副本。 |
| `tunnelInterface` | `st-wg0` | 它的 IPv4 地址就是节点的 InternalIP。 |
| `rdma.hca` | `0` | `rdma/hca` 容量。 |
| `rdma.available` | `false` | 容器能否打开 HCA。 |
| `rdma.socketInterface` | | 没有 RDMA 时 NCCL/Gloo 用的网卡。 |
| `storageClasses` | | StorageClass 名到本地目录：该类的 PV 就是这个目录。 |
| `labels` | | 节点自己担保的额外标签，例如 `storage.rlark.io/<id>=true`。 |
| `provided` | | DaemonSet（`namespace/name`）：它们的 Pod 报为运行中、不启动。 |
| `registryCAs` | | 镜像仓库 `host:port` 到它证书的 CA 文件；这些仓库直连，不走环境里的代理。 |
| `keepalive` | | 在没有容器占用的每块 GPU 上运行的命令，`{gpu}` 替换成 `/dev/nvidiaN` 的 N。GPU 分给容器前先停掉它。平台会回收长时间空闲的 GPU。 |
| `keepaliveHeld` | | 同上，但在有容器占用的每块 GPU 上运行：没有请求的推理服务看起来也是空闲。命令必须能给容器让路。两项都用放在 `<state>/bin/` 的 `astribot/container-node/gpu_keepalive.py`，这一项加 `--held`；什么时候算、占多少显存见它的文件头。 |

## proot

一个容器的所有进程和线程都由同一个 proot 跟踪，它唯一的跟踪线程服务整个容器。上游 v5.5.0 撑不住 Fleet 的 Ray 节点（几千个线程）：

- 每次停下都用 `waitpid(-1, __WALL)` 收，内核要从最新的线程起把跟踪的线程列表走一遍。约 9000 个线程时每次停下约 330 us，长寿线程（raylet、驱动的主线程）等得最久。Ray 默认按 CPU 数预启动 worker 时，raylet 不再回应它的 agent，节点起不来。
- Ubuntu 22.04 的 proot 5.1.0 还不翻译 `statx`，`ls`、`stat`、`cp` 看不到只在容器根目录里的路径。

`astribot/container-node/proot/proot.patch`（基于 v5.5.0）改的是 proot 怎么等、跟踪什么，不改路径翻译：

- 经 signalfd 收 `SIGCHLD` 得知谁停了，用 `waitpid(tid)` 收（5.15 上是 O(1)）；合并掉的信号由限速的扫描补上；新线程、新子进程的停下跟它的创建者一起马上收；
- 用 pid 哈希找 tracee，结束的 tracee 在自己的列表里释放，每个 tracee 记着自己的子进程，没有哪一步要走遍所有 tracee；
- 只有模拟的 ptracer 要求时才开 `PTRACE_O_TRACEEXIT`；`prctl` 只拦 proot 处理的几个选项，`prlimit64`/`setrlimit` 只拦 `RLIMIT_STACK`；没有模拟 ptracer 等待时 `wait4` 不再停在出口；
- 非主线程 `execve` 时，主线程的 pid、父进程和子进程交给这个线程（原版 proot 会让程序崩掉）。

用 160 CPU 的 Ray 节点（Fleet 运行镜像）测：162 个预启动 worker 约 30 s 全部注册（原生 6 s；原版 proot 起不来），4000 个线程中老线程的一次 `stat` 22 us（原版 229 us，原生 1.5 us），稳态跟踪线程约占 16% 个核。仍有的差别：一个容器的进程仍共用一个跟踪线程，容器里别处的一阵停下会让某个线程的 clone 或系统调用晚几十毫秒。这个节点上 Fleet rollout 的事件循环仍约每分钟一次超过 0.2 s，20 轮的 Run 里每台机器人有几次超过 1 s（裸金属约 1.5 小时一次）。在已分析卡顿转储的那一次 20 轮 Run 里（53 次卡顿），每次循环线程都停在往 stdout 的 `print` 里，在等 GIL 或它的管道；根因还没钉死（在这个节点上用“每个请求起一个线程 + stat 风暴”复现，循环最长只卡 40 ms），靠下面的跟踪线程报告来确认。多个跟踪线程或 seccomp user notification 能去掉它。

为分清跟踪线程是忙不过来还是被卡住，它把每个处理超过 20 ms 的停下（警告 `stop of pid … took … ms`）和每分钟的负载（`tracer: N stops in 60 s, busy …%, busiest second …%, longest stop … ms`）写到容器的 stderr。这里的“一秒”从窗口起点到起点后至少 1 s 的第一个停下，负载是这段时间里花在停下上的比例，不会超过 100%。

proot 程序没有声明式下发：每个 container-node 节点在自己的状态目录里用 `build.sh` 编，补丁更新后要有人在节点上重编才生效。代理启动时把它拷到 `<workDirectory>/proot`（权限 0755），容器用这份运行：以别的用户运行的容器（`station-agent` 是 65532）进不了 0700 的状态目录；所以重编的 proot 在代理重启后才生效。

评审发现的补丁遗留问题，Fleet 的负载都碰不到：

- 父进程在 fork 事件被处理前被杀，而有活着的 subreaper（`tini -s` 这类 init，或设了 `PR_SET_CHILD_SUBREAPER`）时，这个子进程会一直停着直到 subreaper 退出，期间跟踪线程每 1 ms 扫一次。上游 proot 也会让这种子进程一直停着。
- 非主线程 fork 出的子进程，在该线程被 `execve` 取代后再调 `PTRACE_TRACEME`，proot 会崩，跟上游一样。

## 故障与恢复

- **代理重启。**
  - 启动时先杀掉上次运行留下的进程：容器、GPU 保活进程和网关，它们都带标记变量。
  - 每个 Pod 按它的状态重建。原来在运行的容器记为 Terminated，退出码 137（"stopped when the node agent restarted"），再像任何退出一样由重启策略决定：Always 或 OnFailure 下退避后以 `restartCount + 1` 再启动；Never 下保持终止，Pod 失败。已经终止的容器（包括已完成的 init 容器）保持终止。
  - GPU 分配从 `gpus.json` 恢复，容器拿回原来的 GPU。
  - 代理停着期间被删掉的 Pod 会被清理：目录、卷和 GPU。
- **换机器。** 在新机器上用同一份配置运行同一条命令。标识节点的东西都在状态目录里：
  - WireGuard 密钥：SiteNetwork 的声明依然有效；
  - 入网答复：不需要新码；
  - kubelet 证书；
  - 系统 UUID：场站对节点的记录以它为键，换了会冲突。

  镜像、容器根目录和日志在本地，会重建。emptyDir 是空的，所以仍绑在本节点的 Pod 会重跑 init 容器，除非它的重启策略（Never）已经让它结束。已经不存在的 Pod 占着的 GPU 在启动时释放。
- **隧道断了。** `station-gateway` 每次退出后 2 秒重启。每次启动前，和 systemd 一样先跑它的 drop-in 里的 `ExecStartPre=` 行。网关保管器升级时可能替换程序并停掉它。
- **API server 连不上。** 状态和 Lease 每 10 秒重试。运行中的容器继续跑；Lease 过期后，集群会把 Node 看成 NotReady。
- **镜像仓库没有动静。** 拉镜像时 3 分钟收不到任何数据就算失败，由容器的退避重试。
- **启动步骤失败**（拉镜像、挂载、配置）。容器显示和 kubelet 一样的原因：`ErrImagePull`、`ImagePullBackOff`、`CreateContainerConfigError`、`CreateContainerError`、`RunContainerError`。挂载每 10 秒重试一次，并发出 `FailedMount` 事件。
- **入网被拒，或答复的是别的节点或集群。** 命令带着原因退出，什么也不保存。重新发码。

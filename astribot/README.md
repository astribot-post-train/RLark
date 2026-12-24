# astribot：本分叉加在 RLark 上的东西

本仓库 = 官方 RLark（当前合并基线 `d06745e`）+ Astribot 的场站、机器人 Addon、站点镜像仓库、存储与发布工具。产品分支为 `astribot/main`。上游同步和最初的快照导入历史见 [upstream.md](docs/upstream.md)。

## 东西在哪

| 位置 | 内容 |
|---|---|
| `astribot/station/` | 场站节点：CRD 类型（`api/v1alpha1`）、station-controller、隧道拓扑计算（`network`）、节点安装器（`bootstrap`）、RBAC 和 DaemonSet 清单（`deploy`）、运维脚本（`hack`）。独立 Go module |
| `astribot/station-gateway/` | 每台节点的 WireGuard 隧道程序，连同经它到办公室网段（如 NAS）的转发。独立 Go module |
| `astribot/s1u/` | Addon `s1u-robot` 的镜像（tuner、orin、power、相机 video、clock）和测试；`robot_ssh.sh`：在开发机上跑一次，之后 `ssh <节点名>` 进 x86、`ssh <节点名>-orin` 进 Orin（公钥登记到 SSH 公钥页，s1u-robot 够不着的机器人用一次密码放上）；共用的机器用 role 为 user 的服务账号定时跑 `robot_ssh.sh --refresh`，只刷新 ssh_config 和 known_hosts |
| `astribot/csi-rclone-ks3/` | rclone CSI 节点插件的 KS3 补丁和构建脚本 |
| `astribot/release/` | 构建（`build.sh`、`run.sh`）、发布文件（`releases/`）、环境（`environments/live.yaml`）、控制面 compose、镜像清单 |
| `astribot/docs/` | 本目录的文档；`swagger.yaml` 是我们加的接口（叠在官方 `apps/rlark/docs/api/swagger.yaml` 上，`apps/rlark/pkg/gateway/astribot_swagger_test.go` 检查） |
| `apps/rlark/astribot/` | 要和官方程序链接在一起的 Go 包：`release`、`rlarkctl`（控制台全部操作的命令、`release`、`station register`）、`identity`、`idlerelay`、`kubewrite`（新建或改写 Kubernetes 对象）、`inuse`、`nodeagent`、`nodepath`、`nodessh`、`propagation`（新节点的公钥传到各 peer 没有）、`resident`、`rollout`、`stationresource`（站点网络各程序共用的资源）、`stationidentity`（节点身份和上报格式）、`keyindex`（按 WireGuard 公钥找到节点）、`discoveryscan`（站点扫描的设置、请求和记录）、`sitenetwork`（站点网络给控制台看的样子）、`stationapi`（Station API）、`stationagent`（节点上的 station-agent）、`nodeadmission`（入网码）、`stationclient`（Gateway 和 station-agent 到 Station API 的连接）、`stationmember`、`storageref`、`typedobject`；程序 `cmd/station-api`、`cmd/station-agent`、`cmd/csi-nodepath` |
| [`astribot/skills/`](skills/rlarkctl-basics/SKILL.md) | 用命令行操作 RLark 的 skill，一个主题一个目录；从 `rlarkctl-basics` 读起 |
| `astribot/docs/design/` | 设计文档和界面原型（`prototype/`） |
| `apps/rlark-ui/src/astribot/` | 控制台我们的页面；测试 `apps/rlark-ui/tests/astribot-*.test.mjs` 和 `apps/rlark-ui/tests/astribot/` |
| `apps/rlark/pkg/addons/catalog/` | 我们加的 Addon：`csi-driver-nodepath`、`node-ingress-shaping`、`node-kernel`、`node-ssh-keys`、`nvidia-gpu`、`package-proxy`、`rdma-device-plugin`、`registry-trust`、`s1u-robot`、`shared-workspace`、`site-registry`、`storage-relay`、`video-relay` |

官方 Go 包里我们加的文件都叫 `astribot_<名字>.go`，所以 `git ls-files '*astribot*'` 列出我们的代码。Addon 清单里的脚本和几个 Addon 相同的清单片段在 `astribot_shared/`。例外只有生成的代码、上面的 Addon 目录和数据库迁移文件（文件名是迁移顺序）。改了哪些官方文件、为什么，见 [upstream.md](docs/upstream.md)。

## 不能随手改的字节

- **已发布的 Addon 版本不可变**。同一个“名字@版本”内容一变，Gateway 就回 409。改 `apps/rlark/pkg/addons/catalog/<名字>/` 下任何文件，同时升它 `addon.yaml` 的 `version`；清单里 `@shared <文件>` 指的脚本或片段在 `apps/rlark/pkg/addons/astribot_shared/`（以 Addon 名字开头的只归那个 Addon，其余几个 Addon 共用；`mount-unit.sh` 和 `volume-image.sh` 节点安装器也用，`astribot/station/bootstrap/` 下是指向它们的符号链接），改了它就升每个用到它的 Addon。
- **发给 Orin 的两个脚本**。`apps/rlark/pkg/addons/catalog/s1u-robot/bootstrap/` 下的 `orin-uplink.sh`（上联）和 `handover/release-entry.sh`（归还）由 `astribot/s1u/orin/orin.py` 生成，必须逐字节等于它的输出（`astribot/s1u/tests/test_s1u.py` 检查）。改了 `s1u-orin-uplink.service`、`release_entry.sh`、`camera_timestamps.py` 或归还时运行的 `remote/` 脚本（`orin_release.py` 的 `PROGRAMS`），就在仓库根目录用 `python3 astribot/s1u/orin/orin.py --uplink-setup > …/orin-uplink.sh`、`… --release-entry > …/handover/release-entry.sh` 重新生成，并升 `s1u-robot` 的版本。`s1u-orin-uplink.service` 的注释还写着旧路径 `extensions/s1u`：它的字节一变，每台 Orin 都会重启上联单元，等下次真要改它时一起改。
- **生成物**（CRD、clientset、deepcopy、控制台的 `src/generated`、`reference/crd.md`）不手改：`make generate`，`make verify-generated` 检查。

## 构建和测试

在仓库根目录：

```bash
(cd api && go build ./... && go test ./...)
(cd apps/rlark && go build ./... && go vet ./... && go test ./...)
for m in astribot/station astribot/station-gateway; do (cd $m && GOWORK=off go vet ./... && GOWORK=off go test ./...); done
make verify-generated
(cd apps/rlark-ui && npm test && npx tsc -b)
python -m pytest astribot/s1u/tests -q
```

真实内核的网络测试只在一次性网络命名空间里跑：

```bash
(cd astribot/station-gateway && unshare -Urn env GOWORK=off STATION_NETNS_TEST=1 go test -p 1 -run TestKernel ./... && unshare -Urnm sh tests/forward-namespace.sh)
```

`s1u-robot` 的镜像：`docker build -f astribot/s1u/Dockerfile .`；它的渲染测试 `cd apps/rlark && go test ./pkg/addons -run S1U`。

`astribot/station` 不在仓库的 Go workspace 里，改了类型后：

```bash
cd astribot/station
GOWORK=off ../../api/bin/controller-gen-v0.18.0 object paths=./api/v1alpha1/...
GOWORK=off ../../api/bin/controller-gen-v0.18.0 crd:crdVersions=v1 paths=./api/v1alpha1/... output:crd:artifacts:config=./config/crd/bases
```

## 文档

| 文档 | 内容 |
|---|---|
| [architecture.md](docs/architecture.md) | 各部件和它们怎么连：控制面、成员集群、Station、Addon、存储、镜像仓库、机器人占用、Fleet 怎么用 RLark |
| [install-join.md](docs/install-join.md) | 新建集群、机器入网、删除节点、重新入网、入网排障 |
| [release.md](docs/release.md) | 构建和上线、发布的 13 个阶段、快速上线、回退 |
| [upstream.md](docs/upstream.md) | 跟官方 RLark：改了哪些官方文件、怎么合入上游新版本 |
| [troubleshooting.md](docs/troubleshooting.md) | 日志在哪、怎么看集群、已知故障和修法 |

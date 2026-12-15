# 机器人主机监控试点

[English](hardware-monitoring.md) · [发布手册](release.md)

[采集端](../addons/catalog/hardware-exporter/addon.yaml)与 [Prometheus](../addons/catalog/hardware-prometheus/addon.yaml) 是独立外置包。通过发布目录核准并发布两个 v0.1.2 包，更新带摘要接口的 Gateway 和配套 CLI。无需重打 s1u-robot 镜像。Prometheus 不开放外部指标端口。

1. 现场核对 RLark 和成员集群，确认 Linux amd64 机器空闲，无 Run、占用、交接、待传数据。两个包的 targets 相同，每项为 `节点名:成员节点UID:管理节点UID`，分号分隔。仅使用当前且唯一的三元组，节点名限 60 字符内的 DNS 标签。确认 /etc/hostname 和 / 同一文件系统，UID 65534 可读三个 proc 文件。不用通配，换机后重新核对并更新两个包。
2. 存储负责人在 server008 的 /var/lib/rlark/hardware-tsdb 持久挂载独占且限额 10 GiB 的文件系统。验证重启后挂载和 65534 写权限。禁用普通根盘目录、共享数据卷及已有声明。[本地 PV](../addons/monitoring/volume.yaml) 声明容量本身不限制实际写入。确认 PVC 已绑定，本地单写卷没有自动故障转移。
3. 限制 rlark-system 写入和服务代理权限。安装前审查[网络策略](../addons/monitoring/network.yaml)，核实本站代理来源 10.254.240.1/32，排除其他策略叠加放行。普通 Pod 通过 Service 及 Pod IP 均不得直连两个服务。特权和宿主网络客户端不能靠此策略隔离。先在隔离集群验证，现场复测。
4. server 设为 server008，按手册先预演，先装策略和卷再装负载。验证抓取成功，重建测试 Prometheus Pod 后由授权代理对比同一历史样本。每 15 秒抓取，超时 4 秒。保留 24 小时或 5 GB，以先到为准，另预留 WAL 与压缩空间。
5. Gateway 更新后使用 `rlarkctl robot hardware s1u-047 --namespace rlark-robot-s1u-01`。仅限有节点读取权的管理员和 fleet-dashboard 操作员服务账号。每次同一命名空间最多 100 个不同节点，只运行固定查询。CPU 为近一分钟整机平均忙碌率，内存按可用量，根盘按空闲量计算。缺失字段为 null，无样本、成员 UID 不符或超过 120 秒的行省略。Fleet 另校验管理 UID。503 下一轮重试。
6. 首台观察 24 小时，和宿主机对比 CPU 偏差不超过 5 个百分点，内存和磁盘不超过 2 个百分点。先开放管理员，再开放本站数采员。随后按 3 台、10 台及其余符合条件的设备逐批扩大。每批观察完整班次，抓取成功率至少 99%，无新增控制超时、重启或掉帧，原接口 p95 增幅不超过 10%。失败时清空 Fleet 名单，按手册回退包，保留隔离策略、PV 和 PVC。恢复前核验身份及旧样本。

v0.1.2 使用站点仓库 registry.rlark.internal:5443/rlark/monitoring。安装前按原摘要镜像 prom/node-exporter v1.9.1 和 prom/prometheus v3.5.0 的 linux/amd64 清单，核对部署文件中的固定摘要。机器人无需直连 Docker Hub。

## 全站名单

本次全站覆盖 47 台，替代上述分批安排。离线节点只登记期望状态，恢复后单独核验。站点成员仅可查看权限范围内的摘要。使用成员集群的 kubectl 和已登录的 rlarkctl，在仓库根目录生成两个 v0.1.2 包的同一 targets 值。实例变化会停止生成，核实身份后重新评审名单及摘要。变更前保存原值，回退时按发布流程恢复两个包的原值，保留卷。

```bash
work=$(mktemp -d)
kubectl --kubeconfig ~/.kube/robot-s1u-01.yaml get nodes -o json > "$work/member.json"
rlarkctl node list --namespace rlark-robot-s1u-01 -o json > "$work/management.json"
python3 astribot/addons/monitoring/targets.py astribot/addons/monitoring/office.json "$work/member.json" "$work/management.json"
```

样本年龄从最近一次成功抓取的时间算起。最新抓取失败的节点不返回。

## CPU 温度与节点历史

在场站管理打开机器人详情，选择「硬件监控」。相机与登记操作保留在「概览」。管理员可切换整机 CPU、CPU 封装温度、内存和系统盘。1、6、24 小时分别按 15、60、300 秒取点。空白区间表示缺样，实际时长受保留上限影响。每 15 秒刷新整机与各逻辑 CPU 近一分钟占用，编号对应系统逻辑 CPU。

两个 v0.1.2 包沿用固定镜像。确认非特权采集进程可读现有 sysfs 热区的 type、mode、policy 和 temp。Prometheus 仅保留 x86_pkg_temp。摘要增加摄氏温度 temperature（最高封装温度）及按逻辑编号索引的 cores。缺传感器时不显示读数，不用 NVMe 或 Orin 替代，不增加宿主机挂载。按发布流程更新抓取配置和采集器，对照主机温度并复核原有三项指标。温度历史从首次成功采集开始。回退时保留时序卷。

浏览器入口还需同步更新 Gateway、CLI、UI、公网 Nginx 和 Caddy 规则。可用 `rlarkctl robot hardware-history s1u-047 --namespace rlark-robot-s1u-01 --metric temperature --hours 24` 核对。仅管理员可读的 hardware-history 接口核对当前成员 UID，只接受固定指标和时间窗口，返回起点、步长和可空数值数组，不接受外部 PromQL。Fleet 服务账号仍只读摘要。扩大范围前验证访客拒绝、跳转、断点、换机和恢复。

# 网络观测 M0 联调契约

版本 `network-observability/v1alpha1`。样例与实际 API 使用同一组字段语义。

## 路径与数据

| 类型 | 字段与约束 |
| --- | --- |
| `NodeRef` | `name` 为登记 Node CR 的 `metadata.name`，`uid` 为当前 Node CR 的实例 UID，`clusterId` 为 Cluster CR 的 `metadata.name`。节点成员关系以 `Cluster.spec.agentNamespace` 为准。 |
| `Path` | `pathId` 为不透明稳定 ID，另含 `source`、`destination`、`transport`（`direct_tcp` 或 `ssh_relay`）、`probeConfigured`、`businessExpected`。同一方向可有多条路由，反向、实例重建或实际路由变化使用独立 `pathId`。 |
| `PathHealth` | `sourceOnline`、`destinationOnline` 分别为 `true`、`false` 或 `null`（未知）。`probeState` 取 `unconfigured`、`queued`、`unsupported`、`insufficient_samples`、`healthy`、`degraded`、`timeout` 或 `unknown`，另有可空的有限枚举 `reason`。 |
| `BusinessSample` | `windowStart`、`windowEnd`、`lastUpdatedAt`、`state`、`upBps`、`downBps`。速率为非负数或 `null`。仅在完整覆盖窗口内从源端成功转发的两方向应用字节计算速率。诊断探针和路由控制字节不计入。 |
| `ProbeSample` | `windowStart`、`windowEnd`、`lastUpdatedAt`、`state`、`settledCount`、`timeoutCount`、`successCount`、`rttP50Ms`、`rttP95Ms`。`settledCount = timeoutCount + successCount`，零分母时超时率为空。分位数随成功样本量不足而为空。 |
| 数据源状态 | 每类数据分别取 `fresh`、`stale`、`missing`、`unavailable`、`unsupported`。`stale` 可带最后已知读数和时间。`missing`、`unavailable`、`unsupported` 的当前读数为空。单个数据源变旧不改变另一数据源状态。 |

所有时间用 RFC 3339 UTC。探针结果按已发起且收到有效响应或到期结算的窗口聚合。停调度、采集断开、未到期的探针不产生超时。最新状态在服务端随快照判断，历史查询保留窗口质量等级和缺失点。

## 页面快照

- 摘要、拓扑和路径查询共用 `snapshotId` 与登记节点范围。`cluster` 和 `node` 同时使用时，分别在路径任一端匹配，然后取交集。有节点筛选时登记节点数计所选节点，其他节点按路径展示。仅选集群时计该集群登记节点。正式深链的节点参数使用实例 UID，原型使用唯一模拟节点名。
- 探测覆盖分母取范围内所有 `probeConfigured` 路径，分子取该集合中探测 `fresh` 的路径。业务采集覆盖分母取范围内所有 `businessExpected` 路径，分子取该集合中业务 `fresh` 且读数有效的路径。两个集合允许部分重叠。
- 业务速率为范围内同一完整采集窗口的有效路径速率之和，注明聚合覆盖和窗口。异常计数来自新鲜探测结果中的 `degraded` / `timeout`。业务数据过期不影响该计数。
- 最小联调样例覆盖双向 SSH、集群内直连、只有业务、只有诊断、业务零值与探测过期并存、采集不可用、旧 Agent、节点离线及从未测量。再生成 50 节点、200 条有向诊断路径验证集群聚合、节点筛选和下钻。

## 实测与身份验收

- 在两套隔离 Kubernetes 集群放置三个固定诊断端点。A、B 分置集群一的两台节点，C 位于集群二。只验证 A→B、B→A、A→C、C→A。每次保留源端请求标识、目标端收到该标识并回包的证据、源端 RTT 及可核对的路由证据。直连证据来自源侧实际拨号分支，SSH 证据同时覆盖控制面中继。直接访问服务 IP 或管理 SSH 结果只记为环境检查。
- 用每节点独立身份验证凭证与集群、当前 RLark Node UID 的绑定。正常上报、轮换后上报应成功。共享证书、同集群其他节点、其他集群、撤销凭证及同名重建前的旧 UID 应被拒绝。登记和首次签发由管理员控制，后续批量发证和投递机制以预览结果决定。
- 记录构建版本、环境、命令和四个方向的实际读数。接通前以模拟标签显示样例，真实结果另记。无法取得路由证据的路径类型在预览中显示未支持。

### Server 上报契约

Server 启用 `--network-observability` 及 PostgreSQL 后在双向 TLS 接口注册两个预览端点。

| 端点 | 请求和响应 |
| --- | --- |
| `POST /api/network-telemetry/v1alpha1/certificates` | 管理员凭证提交 `node` 和 `csrPem`。由节点生成 CSR 和保留私钥，控制面核对登记后返回 `certPem`、`expiresAt`、`serialNumber` 与 `subjectKeyId`。存量证书以管理员显式撤销或到期为止。 |
| `POST /api/network-telemetry/v1alpha1/batches` | 独立节点凭证提交 `version`、`source`、进程 `epoch` 及闭合的 `windows`。上报用的节点引用为 `clusterId`、Node CR 的 `name` 和 `uid`。每批至多 16 个目的节点、128 个窗口和 256 KiB。同批内不能重复同一路径窗口。每个源节点 UID 全库最多保留 4096 行。写入并发、频率和退避按 HTTP 429 与 `Retry-After` 处理。提交成功返回 204，相同路径、进程和序号的重试保留首次提交。 |

窗口带目的节点引用、传输类型、路由 ID、正整数序号和起止时间。业务源提交有效覆盖期间的双向转发字节增量，诊断源提交已结算的超时次数及成功探针 RTT 微秒值。任一数据源可为空。Server 在接收时校验两端仍属于相应登记集群且 UID 为当前实例。证书绑定集群实例 UID 和节点 UID。角色权限仅允许上报。完成轮换后，用响应返回的十进制 serial 和 hex SKI 调用既有 mTLS 撤销接口撤销旧证书。

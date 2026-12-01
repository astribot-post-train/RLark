# 网络观测 M0 联调契约

版本 `network-observability/v1alpha1`。样例与实际 API 使用同一组字段语义。

## 路径与数据

| 类型 | 字段与约束 |
| --- | --- |
| `NodeRef` | `name` 为登记 Node CR 的 `metadata.name`，`uid` 为当前 Node CR 的实例 UID，`clusterId` 为 Cluster CR 的 `metadata.name`。节点成员关系以 `Cluster.spec.agentNamespace` 为准。 |
| `Path` | `pathId` 为不透明稳定 ID，另含 `source`、`destination`、`transport`（`direct_tcp` 或 `ssh_relay`）、`probeConfigured`、`businessExpected`。同一方向可有多条路由，反向、实例重建或实际路由变化使用独立 `pathId`。 |
| `PathHealth` | `sourceOnline`、`destinationOnline` 分别为 `true`、`false` 或 `null`（未知）。`probeState` 取 `unconfigured`、`queued`、`unsupported`、`insufficient_samples`、`healthy`、`degraded`、`timeout`、`unreachable` 或 `unknown`，另有可空的有限枚举 `reason`。 |
| `BusinessSample` | `windowStart`、`windowEnd`、`lastUpdatedAt`、`state`、`upBps`、`downBps`。速率为非负数或 `null`。仅在完整覆盖窗口内从源端成功转发的两方向应用字节计算速率。诊断探针和路由控制字节不计入。 |
| `ProbeSample` | `windowStart`、`windowEnd`、`lastUpdatedAt`、`state`、`settledCount`、`timeoutCount`、`disconnectCount`、`successCount`、`rttP50Ms`、`rttP95Ms`、`connectP50Ms`、`connectP95Ms`。`settledCount = timeoutCount + disconnectCount + successCount`，零分母时应答缺失率为空。连接建立和应用回包分别计时。旧探针成功样本仍计成功次数，其混合时延不参与两个分位数；至少五个新版成功样本才提供分位数。 |
| 数据源状态 | 每类数据分别取 `fresh`、`stale`、`missing`、`unavailable`、`unsupported`。`stale` 可带最后已知读数和时间。`missing`、`unavailable`、`unsupported` 的当前读数为空。单个数据源变旧不改变另一数据源状态。 |

Agent 启动时先上报路径配置，之后按闭合窗口更新业务或探测。只启用探针的路径没有业务速率。探针带按发生顺序排列的结果，有效回包、超时、建连失败和确认断开计入分母。目标忙碌、无效回包、目的侧车未确认、回显工作负载不可用（`target_unavailable`）和路由不匹配单独返回原因。目标忙碌、无效回包、侧车未确认和回显工作负载不可用保留窗口内其余已结算的样本。所有时间用 RFC 3339 UTC。探针结果按已发起且收到有效响应或到期结算的窗口聚合。停调度、采集断开、未到期的探针不产生超时。最新状态在服务端随快照判断，历史查询保留窗口质量等级和缺失点。

## 页面快照

- 摘要、拓扑和路径查询共用 `snapshotId` 与登记节点范围。`cluster` 和 `node` 同时使用时，分别在路径任一端匹配，然后取交集。有节点筛选时登记节点数计所选节点，其他节点按路径展示。仅选集群时计该集群登记节点。正式深链的节点参数使用实例 UID，原型使用唯一模拟节点名。
- 探测覆盖分母取范围内所有 `probeConfigured` 路径，分子取该集合中探测 `fresh` 的路径。业务采集覆盖分母取范围内所有 `businessExpected` 路径，分子取该集合中业务 `fresh` 且读数有效的路径。两个集合允许部分重叠。业务覆盖只统计显式配置路由。
- 业务速率为范围内各路径最近完整且新鲜窗口的有效速率之和，注明聚合覆盖和新鲜度。异常计数来自新鲜探测结果中的 `degraded` / `timeout` / `unreachable`。业务数据过期不影响该计数。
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
| `POST /api/network-telemetry/v1alpha1/batches` | 独立节点凭证提交 `version`、`source`、进程 `epoch` 及闭合的 `windows`。上报用的节点引用为 `clusterId`、Node CR 的 `name` 和 `uid`。每批至多 16 个目的节点、128 个窗口和 256 KiB。同批内不能重复同一路径窗口。每个源节点 UID 全库最多保留 4096 行。写入并发、频率和退避按 HTTP 429 与 `Retry-After` 处理。全部成功返回 204。目的实例失效时返回 200，`rejectedWindows` 列出请求内从 0 开始的窗口下标，原因为 `destination_unregistered`。该应答表示其他窗口已提交。源凭证与登记不匹配时整批拒绝。相同路径、进程和序号的重试保留首次提交。 |

窗口带目的节点引用、传输类型、路由 ID、正整数序号和起止时间。Agent 在窗口中附带用于匹配实际转发路径的 `destinationNamespace`，服务端核对它与目的集群管理登记的 `AgentNamespace` 一致。业务源提交有效覆盖期间的双向转发字节增量，诊断源提交已结算的超时次数及成功探针 RTT 微秒值。任一数据源可为空。Server 在接收时校验两端仍属于相应登记集群且 UID 为当前实例。证书绑定集群实例 UID 和节点 UID。角色权限仅允许上报。完成轮换后，用响应返回的十进制 serial 和 hex SKI 调用既有 mTLS 撤销接口撤销旧证书。

### 管理页读接口

以下接口使用 Gateway 的管理员 JWT。集群参数为 Cluster CR 的名称，节点参数为 Node CR 的 UID。端点可空字段以 JSON `null` 表示。所有快照共用一个服务端时间。

| 请求 | 响应 |
| --- | --- |
| `GET /api/v1/network/overview?cluster=&node=` | `version`、`snapshotId`、`serverTime`、`clusters`（`{id,name}`）、`nodes`（`NodeRef[]`）、`paths`（有限的拓扑边，使用下述 `PathSummary`）、`coverage` 及 `topologyTruncated`（超过 400 条时为 true，路径表仍可分页读取完整快照）。 |
| `GET /api/v1/network/paths?snapshotId=&cluster=&node=&cursor=&limit=&transport=&state=&source=&destination=&sort=&order=` | `snapshotId`、`items`（`PathSummary[]`）、可空 `nextCursor`、`total`。源和目的筛选使用节点 UID。排序值为 `state`、`upBps`、`timeoutRate`、`noReplyRate`、`rttP95Ms`、`updatedAt`，顺序为 `asc` 或 `desc`。`timeoutRate` 仅按超时次数计算，`noReplyRate` 同时计入断开和建连失败。页面可透过源、目的及集群范围缩小结果。 |
| `GET /api/v1/network/paths/:id/samples?snapshotId=&rangeSeconds=` | `snapshotId`、`pathId`、`points`（`{windowStart, windowEnd, business, probe}`）。可选范围 300 或 900 秒。趋势使用一分钟展示桶，每点使用该桶内的数据，缺失窗口保留空点。 |

`PathSummary` 由 `Path` 与 `health: PathHealth`、`business: BusinessSample | null`、`probe: ProbeSample | null` 组成。路径两端均为对象形式的 `NodeRef`。空采集样本与有效零字节独立表示。超时率可由已结算探针计算。覆盖对象含 `registeredNodes`、`configuredProbes`、`freshProbes`、`expectedBusinessPaths`、`freshBusinessPaths`、`anomalies`、`probeUpdatedAt`、`businessUpdatedAt`、`businessRateBps`。读接口统一用 409 表示快照已过期，刷新快照后重试。开关关闭时接口用 404，依赖暂时不可用时用 503，沿用 Gateway 错误结构。

前端联调使用对象形式端点和整数 bit/s。静态原型使用唯一模拟节点名引用样例，加载测试夹具时转换为读接口形状。

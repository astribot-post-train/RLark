# AstriGuard MCP 服务

`astriguard-mcp` 是基于 Go 实现的 Astribot 专用 Model Context Protocol（MCP）服务（位于 `apps/rlark/astribot/mcp` 与 `apps/rlark/cmd/astriguard-mcp`）。它通过 JSON-RPC 2.0 提供 `stdio` 和 HTTP（Streamable HTTP + SSE）双传输协议，对外暴露只读资源查询、KPFS 机器人资产扫描以及带归属校验的 AgentSim Job 生命周期工具。

> **API 边界：** `astriguard-mcp` 仅转发请求到 RLark Gateway 既有的 `/api/v1/rlinf.io/v1alpha1/` 路由，并透传 Bearer Token；不会新增未登记的 Gateway 路由，也不会绕过 Gateway RBAC。

## 传输模式与配置项

| 参数 / 环境变量 | 默认值 | 说明 |
|-----------------|--------|------|
| `--transport` | `stdio` | 传输模式：`stdio` 或 `http`。 |
| `--listen` | `:8762` | `--transport=http` 时的监听地址。 |
| `--gateway-url` / `RLARK_GATEWAY_URL`（回退 `RLARKCTL_URL`，再回退 `rlarkctl` 登录配置） | *（必填）* | RLark Gateway 基础 `http://` 或 `https://` 地址（不含查询参数或 fragment）。 |
| `--token-file` / `RLARK_TOKEN_FILE` | `""` | 可选的静态 Bearer Token 文件路径。 |
| `RLARK_TOKEN`（回退 `RLARKCTL_TOKEN`，URL 匹配时再回退 `rlarkctl` 登录配置） | `""` | 未指定 `--token-file` 时使用的静态 Bearer Token。 |
| `--robot-assets-root` / `ASTRIGUARD_ROBOT_ASSETS_ROOT` | `/mnt/xc_kpfs/regular/post_train/agent_sim/robots` | 扫描 `<robot_type>/<sdk_version>` 资产包的根目录。 |

使用 `--transport=http` 时提供以下端点：

- `GET /healthz`：返回 `200 OK` 及服务状态 JSON。
- `POST /mcp`：处理 JSON-RPC 2.0 请求（默认返回 `application/json`；当 `Accept` 包含 `text/event-stream` 且不包含 `application/json` 时返回 SSE 帧）。通知消息返回 `202 Accepted`。请求头中的 `Authorization: Bearer <token>` 会按请求透传给 RLark Gateway，优先于静态 Token。
- `GET /mcp`：建立 SSE 长连接并发送指向 `/mcp` 的初始 `endpoint` 事件。

支持的 MCP 方法：`initialize`、`notifications/initialized`、`ping`、`tools/list`、`tools/call`。

## 依赖的 Gateway 路由

| 操作 | 方法与路径 |
|------|-----------|
| 列出机器人 / 算力节点 | `GET /api/v1/rlinf.io/v1alpha1/nodes`（可选 `?namespace=...`） |
| 读取机器人标定信息 | `GET /api/v1/rlinf.io/v1alpha1/nodes/{name}?namespace=...` |
| 提交 AgentSim Job | `POST /api/v1/rlinf.io/v1alpha1/jobs` |
| 查询 AgentSim Job | `GET /api/v1/rlinf.io/v1alpha1/jobs/{name}` |
| 停止（挂起）AgentSim Job | `PATCH /api/v1/rlinf.io/v1alpha1/jobs/{name}`，请求体 `{"spec":{"suspended":true}}` |

## 工具列表

### `astriguard_list_robots`（只读）

列出带有 `metadata.labels["rlark.io/robot-model"]` 的 RLark Node，支持可选 `namespace` 过滤。返回 `name`、`displayName`、`place`、`model`、`holder`、`power`、`calibrated`、`claim` 和 `namespace`。

### `astriguard_get_robot_calibration`（只读）

通过 `GET /api/v1/rlinf.io/v1alpha1/nodes/{name}?namespace={ns}` 读取机器人 Node 并返回其相机标定记录。

| 参数 | 必填 | 说明 |
|------|------|------|
| `name` | 是 | 机器人 Node 名称（例如 `s1u-034`）。 |
| `namespace` | 否 | 机器人 Node 命名空间。省略时通过 `ListNodes` 自动查找；找不到或存在重名冲突时返回错误。 |

返回 `{name, namespace, robot_type, calibrated, calibrated_date, cameras, raw_calibration}`：

- `robot_type` 来自 `metadata.labels["rlark.io/robot-model"]`。
- `calibrated_date` 来自 `metadata.labels["rlark.io/calibrated"]`。
- `raw_calibration` 与 `cameras` 解析自 `metadata.annotations["rlark.io/robot-calibration"]`。
- 仅当 `rlark.io/calibrated` 标签和有效的 `rlark.io/robot-calibration` JSON 同时存在时，`calibrated` 才为 `true`。未标定机器人会正常返回 `calibrated: false`、`calibrated_date: ""`、`cameras: {}`、`raw_calibration: null`，不会报错。
- 若 `rlark.io/robot-calibration` 注解内容不是合法 JSON，则返回明确的解析错误。

### `astriguard_list_compute`（只读）

列出非机器人节点（不含 `rlark.io/robot-model` 标签）。支持可选 `namespace` 和 `gpu_only` 过滤。返回 `name`、`namespace`、`capacity`、`allocatable`、`unschedulable`、`ready` 和 `phase`。

### `astriguard_list_robot_assets`（只读）

扫描 `<ASTRIGUARD_ROBOT_ASSETS_ROOT>/<robot_type>/<sdk_version>`，返回 `robot_type`、`sdk_version`、`kpfs_path`，以及可选的 `default_spec`（读取 `default_spec.json` 或 `default_spec.yaml`，上限 256 KiB）。

- 根目录不存在时返回空列表且不报错。
- 过滤参数必须匹配 `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`，拒绝 `..` 和斜杠等路径穿越字符。
- 解析后越出真实根目录的符号链接会被跳过。

### `astriguard_submit_agentsim_job`

校验参数并生成规范的 RLark `Job`（`rlinf.io/v1alpha1`），采用 `rlinf.io/ray` `v1` workload 与 `rlinf.io/kubernetes-deployment` `v1` carrier 契约。

| 参数 | 必填 | 默认值与校验规则 |
|------|------|-----------------|
| `mode` | 是 | `interactive`（固定 1 GPU，运行 `agentsim all`）或 `episode_pool`（1–64 GPU，运行 `agentsim episode-server`）。 |
| `robot_type` | 是 | 安全路径段（`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`）。 |
| `sdk_version` | 是 | 安全路径段。 |
| `session_id` | 是 | 小写标识（`^[a-z0-9][a-z0-9-]{0,47}$`）。 |
| `gpus` | 否 | `1`（范围 `1..64`；`interactive` 模式严格要求为 `1`）。 |
| `replicas` | 否 | `1`（范围 `1..64`）。 |
| `image` | 否 | `registry.rlark.internal:5443/rlark/agentsim:dev`。 |
| `job_name` | 否 | `agentsim-<session_id>`（小写 DNS 标签，最长 63 字符）。 |
| `domain` | 否 | `agentsim`。 |
| `cluster_id` | 否 | 设置 `spec.tasks[0].placement.nodeSelector["rlark.io/cluster-id"]`。 |
| `robot_name` | 否 | 查询对应机器人 Node，并将 `rlark.io/calibrated` 与 `rlark.io/robot-calibration` 注入到 Job 注解及环境变量（`AGENTSIM_CALIBRATED`、`AGENTSIM_ROBOT_CALIBRATION`）。 |
| `robot_namespace` | 否 | 当同名机器人存在于多个命名空间时必填。 |
| `dry_run` | 否 | 为 `true` 时仅返回校验后的 Job 对象，不调用 `POST /api/v1/rlinf.io/v1alpha1/jobs`。 |

生成的 Job 统一包含：

- 归属标签：`metadata.labels["rlark.io/workload"] = "agentsim"`。
- 通过 `storage.rlark.io` CSI 驱动引用 `storage: kpfs` 的子路径挂载（只读与读写分离为两个 CSI Volume，以符合 `csi.readOnly` 作用于整卷的语义）：
  - `kpfs-ro`（`readOnly: true`）：`/robot`（`post_train/agent_sim/robots/<robot_type>/<sdk_version>`）、`/assets`（`post_train/agent_sim/assets`）、`/fleet/runner`（`post_train/fleet/runner`）。
  - `kpfs-rw`：`/cache`（`post_train/agent_sim/cache/isaac`）、`/workspace`（`post_train/agent_sim/sessions/<session_id>`）。

### `astriguard_get_agentsim_job`（只读）

查询 Job 并返回 `name`、`phase`、`suspended`、`generation`、`observedGeneration`、`workloadLabel`、`ownershipVerified` 及派生的 `endpoints`（API 路径、模式与容器端口）。

消费方在依据 `phase` 判断最新 Spec 状态前，应比较 `observedGeneration` 与 `generation`。

### `astriguard_stop_agentsim_job`

先读取目标 Job 并校验 `metadata.labels["rlark.io/workload"] == "agentsim"`：

- 缺失该标签或取值不符时，**严格拒绝**并返回错误，**不会**发送挂起请求。
- 校验通过后，发送 `PATCH /api/v1/rlinf.io/v1alpha1/jobs/{name}`，请求体为 `{"spec":{"suspended":true}}`。

## 标准 Job 模板

可参考 `astribot/deploy/agentsim-job.yaml`，其中包含 `interactive` 与 `episode_pool` 两个标准清单，默认镜像为 `registry.rlark.internal:5443/rlark/agentsim:dev`，并配置了上述 `kpfs` 子路径挂载。

## 快速启动

```bash
cd apps/rlark
go build -o bin/astriguard-mcp ./cmd/astriguard-mcp

# stdio 模式
RLARK_GATEWAY_URL=https://rlark.example.com RLARK_TOKEN="<bearer-token>" \
  ./bin/astriguard-mcp --transport stdio

# HTTP 模式（Streamable HTTP POST /mcp、SSE GET /mcp、健康检查 GET /healthz）
RLARK_GATEWAY_URL=https://rlark.example.com \
  ./bin/astriguard-mcp --transport http --listen :8762
```

## 已知限制

- `astriguard_get_agentsim_job` 返回的 `endpoints` 来自 Job 声明的端口与元数据，不包含动态 Pod IP 或外部网关域名。
- 停止操作通过设置 `spec.suspended=true` 触发有序停止，实际转为 `Stopped` 并在 `ArchiveTTL` 后归档依赖控制面 Job 控制器。
- 当前 RLark Kubernetes 运行时的 `workload.kind` 固定为 `rlinf.io/ray` `v1`，因此启动命令放在 `workload.parameters.run.inline` 中。

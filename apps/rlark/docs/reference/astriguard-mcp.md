# AstriGuard MCP Server

`astriguard-mcp` is an Astribot-specific Model Context Protocol (MCP) server built with Go (`apps/rlark/astribot/mcp` and `apps/rlark/cmd/astriguard-mcp`). It exposes read-only RLark inventory, KPFS robot asset discovery, and ownership-checked AgentSim Job lifecycle tools over JSON-RPC 2.0 using either `stdio` or HTTP (Streamable HTTP + SSE).

> **API boundary:** `astriguard-mcp` forwards requests to the existing RLark Gateway routes under `/api/v1/rlinf.io/v1alpha1/` with Bearer token authentication. It does not introduce new Gateway endpoints or bypass Gateway RBAC.

## Transports and Endpoints

| Flag / Environment Variable | Default | Description |
|-----------------------------|---------|-------------|
| `--transport` | `stdio` | Transport mode: `stdio` or `http`. |
| `--listen` | `:8762` | Listen address when `--transport=http`. |
| `--gateway-url` / `RLARK_GATEWAY_URL` (fallback `RLARKCTL_URL`, then `rlarkctl` login config) | *(required)* | Base `http://` or `https://` URL of the RLark Gateway (no query or fragment). |
| `--token-file` / `RLARK_TOKEN_FILE` | `""` | Optional file containing the static Bearer token. |
| `RLARK_TOKEN` (fallback `RLARKCTL_TOKEN`, then `rlarkctl` login config for matching URL) | `""` | Optional static Bearer token when `--token-file` is not set. |
| `--robot-assets-root` / `ASTRIGUARD_ROBOT_ASSETS_ROOT` | `/mnt/xc_kpfs/regular/post_train/agent_sim/robots` | Root directory scanned for `<robot_type>/<sdk_version>` asset packs. |

When running with `--transport=http`:

- `GET /healthz` returns `200 OK` with service status metadata.
- `POST /mcp` handles JSON-RPC 2.0 requests (`application/json` response by default, or `text/event-stream` when `Accept: text/event-stream` is requested without `application/json`). Notifications return `202 Accepted`. Any incoming `Authorization: Bearer <token>` header is forwarded to the RLark Gateway for that request, overriding the static token.
- `GET /mcp` opens an SSE stream and sends the initial `endpoint` event pointing to `/mcp`.

Supported MCP methods: `initialize`, `notifications/initialized`, `ping`, `tools/list`, and `tools/call`.

## Gateway Routes Used

| Operation | Method and Route |
|-----------|-----------------|
| List robots / compute nodes | `GET /api/v1/rlinf.io/v1alpha1/nodes` (optional `?namespace=...`) |
| Read robot node for calibration | `GET /api/v1/rlinf.io/v1alpha1/nodes/{name}?namespace=...` |
| Submit AgentSim Job | `POST /api/v1/rlinf.io/v1alpha1/jobs` |
| Inspect AgentSim Job | `GET /api/v1/rlinf.io/v1alpha1/jobs/{name}` |
| Suspend AgentSim Job | `PATCH /api/v1/rlinf.io/v1alpha1/jobs/{name}` with `{"spec":{"suspended":true}}` |

## Tools

### `astriguard_list_robots` (read-only)

Lists RLark Nodes that carry `metadata.labels["rlark.io/robot-model"]`. Accepts an optional `namespace` filter. Returns `name`, `displayName`, `place`, `model`, `holder`, `power`, `calibrated`, `claim`, and `namespace`.

### `astriguard_get_robot_calibration` (read-only)

Reads a robot Node via `GET /api/v1/rlinf.io/v1alpha1/nodes/{name}?namespace={ns}` and returns its camera calibration record.

| Parameter | Required | Rules |
|-----------|----------|-------|
| `name` | yes | Robot Node name (for example `s1u-034`). |
| `namespace` | no | Robot Node namespace. When omitted, resolves the namespace via `ListNodes` and fails if not found or ambiguous. |

Returns `{name, namespace, robot_type, calibrated, calibrated_date, cameras, raw_calibration}`:

- `robot_type` comes from `metadata.labels["rlark.io/robot-model"]`.
- `calibrated_date` comes from `metadata.labels["rlark.io/calibrated"]`.
- `raw_calibration` and `cameras` are parsed from `metadata.annotations["rlark.io/robot-calibration"]`.
- `calibrated` is `true` only when both `rlark.io/calibrated` and valid `rlark.io/robot-calibration` JSON are present. Uncalibrated robots return `calibrated: false`, `calibrated_date: ""`, `cameras: {}`, and `raw_calibration: null` without failing.
- Corrupt JSON in `rlark.io/robot-calibration` returns an explicit parse error.

### `astriguard_list_compute` (read-only)

Lists non-robot RLark Nodes (nodes without `rlark.io/robot-model`). Accepts optional `namespace` and `gpu_only` filters. Returns `name`, `namespace`, `capacity`, `allocatable`, `unschedulable`, `ready`, and `phase`.

### `astriguard_list_robot_assets` (read-only)

Scans `<ASTRIGUARD_ROBOT_ASSETS_ROOT>/<robot_type>/<sdk_version>` and returns `robot_type`, `sdk_version`, `kpfs_path`, and optional `default_spec` parsed from `default_spec.json` or `default_spec.yaml` (bounded to 256 KiB).

- If the root directory does not exist, the tool returns an empty list without failing.
- Filter segments are validated against `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$` and reject traversal tokens (`..`, slashes).
- Symlinks resolving outside the real root directory are skipped.

### `astriguard_submit_agentsim_job`

Validates inputs and submits a canonical RLark `Job` (`rlinf.io/v1alpha1`) using the `rlinf.io/ray` `v1` workload contract and `rlinf.io/kubernetes-deployment` `v1` carrier.

| Parameter | Required | Default / Rules |
|-----------|----------|-----------------|
| `mode` | yes | `interactive` (must use 1 GPU; runs `agentsim all`) or `episode_pool` (1–64 GPUs; runs `agentsim episode-server`). |
| `robot_type` | yes | Safe asset segment (`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`). |
| `sdk_version` | yes | Safe asset segment. |
| `session_id` | yes | Lowercase slug (`^[a-z0-9][a-z0-9-]{0,47}$`). |
| `gpus` | no | `1` (range `1..64`; `interactive` strictly requires `1`). |
| `replicas` | no | `1` (range `1..64`). |
| `image` | no | `registry.rlark.internal:5443/rlark/agentsim:dev`. |
| `job_name` | no | `agentsim-<session_id>` (lowercase DNS label, max 63 chars). |
| `domain` | no | `agentsim`. |
| `cluster_id` | no | Sets `spec.tasks[0].placement.nodeSelector["rlark.io/cluster-id"]`. |
| `robot_name` | no | Fetches the robot Node and injects `rlark.io/calibrated` and `rlark.io/robot-calibration` metadata as annotations and environment variables (`AGENTSIM_CALIBRATED`, `AGENTSIM_ROBOT_CALIBRATION`). |
| `robot_namespace` | no | Required if `robot_name` exists in multiple namespaces. |
| `dry_run` | no | When `true`, returns the validated Job manifest without calling `POST /api/v1/rlinf.io/v1alpha1/jobs`. |

Every generated Job carries:

- Ownership label: `metadata.labels["rlark.io/workload"] = "agentsim"`.
- Storage mounts via RLark's `storage.rlark.io` CSI driver referencing `storage: kpfs`:
  - `kpfs-ro` (`readOnly: true`): `/robot` (`post_train/agent_sim/robots/<robot_type>/<sdk_version>`), `/assets` (`post_train/agent_sim/assets`), and `/fleet/runner` (`post_train/fleet/runner`).
  - `kpfs-rw`: `/cache` (`post_train/agent_sim/cache/isaac`) and `/workspace` (`post_train/agent_sim/sessions/<session_id>`).

### `astriguard_get_agentsim_job` (read-only)

Fetches the Job and returns `name`, `phase`, `suspended`, `generation`, `observedGeneration`, `workloadLabel`, `ownershipVerified`, and derived `endpoints` (API path, mode, and declared container ports).

Consumers should compare `observedGeneration` with `generation` before trusting `phase` as fresh for the latest Spec.

### `astriguard_stop_agentsim_job`

Fetches the Job first and verifies `metadata.labels["rlark.io/workload"] == "agentsim"`.

- If the label is missing or has any other value, the tool **refuses** with an error and does **not** send a suspend request.
- If ownership matches, it sends `PATCH /api/v1/rlinf.io/v1alpha1/jobs/{name}` with `{"spec":{"suspended":true}}`.

## Canonical Job Templates

See `astribot/deploy/agentsim-job.yaml` for ready-to-edit `interactive` and `episode_pool` Job manifests using `registry.rlark.internal:5443/rlark/agentsim:dev` and the `kpfs` subpaths above.

## Quick Start

```bash
cd apps/rlark
go build -o bin/astriguard-mcp ./cmd/astriguard-mcp

# stdio mode
RLARK_GATEWAY_URL=https://rlark.example.com RLARK_TOKEN="<bearer-token>" \
  ./bin/astriguard-mcp --transport stdio

# HTTP mode (Streamable HTTP POST /mcp, SSE GET /mcp, health GET /healthz)
RLARK_GATEWAY_URL=https://rlark.example.com \
  ./bin/astriguard-mcp --transport http --listen :8762
```

## Limitations

- `endpoints` returned by `astriguard_get_agentsim_job` reflect declared container ports and Job metadata, not dynamically discovered Pod IPs or external ingress URLs.
- Suspending a Job sets `spec.suspended=true` and relies on the control-plane Job controller to transition `status.phase` to `Stopped` and archive the Job after `ArchiveTTL`.
- In the current RLark runtime, `workload.kind` is fixed to `rlinf.io/ray` `v1`, so `agentsim` commands are placed under `workload.parameters.run.inline`.

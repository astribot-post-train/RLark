import { useEffect, useMemo, useRef, useState } from "react";
import {
  Activity,
  AlertTriangle,
  ArrowUpDown,
  Eye,
  EyeOff,
  Pause,
  Play,
  RefreshCw,
  RotateCcw,
  Search,
} from "lucide-react";
import {
  networkObservabilityApi,
  type NetworkObservabilityClient,
  type NetworkPathSummary,
  type NetworkPathsSort,
  type NetworkProbeState,
  type NetworkTransport,
} from "../api";
import type { Lang } from "../i18n";
import {
  classifyPathStatus,
  createNetworkObservabilityController,
  describeSourceState,
  formatAge,
  formatDirectionalRate,
  formatRateMbps,
  formatRttMs,
  formatNoReplyRate,
  formatUtcClock,
  isAnomalousPath,
  type NetworkMapMetric,
  type NetworkObservabilityState,
  type NetworkTone,
} from "../utils/networkObservability";
import {
  buildNetworkObservabilityPath,
  parseNetworkObservabilityScope,
  type NetworkObservabilityScope,
} from "../utils/route";
import { LiveTopology } from "../astribot/pages/network-observability/LiveTopology";
import { RegistryTopologyView } from "../astribot/pages/network-observability/RegistryTopology";
import { shouldShowRegistryFallback } from "../astribot/pages/network-observability/model";
import { shouldUseDenseGlobalTopology } from "../astribot/pages/network-observability/denseTopology";
import { PathDetail } from "./network-observability/PathDetail";
import { Topology } from "./network-observability/Topology";
import { formatTransport } from "./network-observability/formatTransport";

interface NetworkObservabilityPageProps {
  lang: Lang;
  api?: NetworkObservabilityClient;
  onDisabled?: () => void;
}

const PROBE_STATE_OPTIONS = [
  { value: "", zh: "全部探测状态", en: "All probe states" },
  { value: "unreachable", zh: "不可达", en: "Unreachable" },
  { value: "timeout", zh: "超时", en: "Timeout" },
  { value: "degraded", zh: "降级", en: "Degraded" },
  { value: "healthy", zh: "正常", en: "Healthy" },
  { value: "queued", zh: "排队中", en: "Queued" },
  { value: "insufficient_samples", zh: "样本不足", en: "Low samples" },
  { value: "unconfigured", zh: "未配置", en: "Unconfigured" },
  { value: "unsupported", zh: "不支持", en: "Unsupported" },
  { value: "unknown", zh: "未知", en: "Unknown" },
] satisfies Array<{ value: NetworkProbeState | ""; zh: string; en: string }>;

function formatConnectP95Ms(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms)) return "—";
  return `${Number.isInteger(ms) ? ms : Number(ms.toFixed(1))} ms`;
}

export function NetworkObservabilityPage({
  lang,
  api = networkObservabilityApi,
  onDisabled,
}: NetworkObservabilityPageProps) {
  const zh = lang === "zh";
  const [mapMetric, setMapMetric] = useState<NetworkMapMetric>("rtt");
  const [searchText, setSearchText] = useState("");
  const [cursorHistory, setCursorHistory] = useState<string[]>([]);
  const anomalyCursorRef = useRef(0);
  const onDisabledRef = useRef(onDisabled);
  onDisabledRef.current = onDisabled;

  const controllerRef = useRef<ReturnType<
    typeof createNetworkObservabilityController
  > | null>(null);
  if (!controllerRef.current) {
    controllerRef.current = createNetworkObservabilityController({
      api,
      initialScope: parseNetworkObservabilityScope(),
      onDisabled: () => onDisabledRef.current?.(),
    });
  }
  const controller = controllerRef.current;
  const [state, setState] = useState<NetworkObservabilityState>(() =>
    controller.getState(),
  );

  useEffect(() => {
    const unsubscribe = controller.subscribe(setState);
    controller.start();
    const handlePopState = () => {
      const parsed = parseNetworkObservabilityScope(window.location.search);
      const current = controller.getState().scope;
      if (parsed.cluster !== current.cluster || parsed.node !== current.node) {
        setCursorHistory([]);
        void controller.setScope(parsed);
      }
    };
    window.addEventListener("popstate", handlePopState);
    return () => {
      window.removeEventListener("popstate", handlePopState);
      unsubscribe();
      controller.stop();
    };
  }, [controller]);

  const syncScope = (nextScope: NetworkObservabilityScope, pathId?: string) => {
    const nextPath = buildNetworkObservabilityPath(nextScope);
    if (window.location.pathname + window.location.search !== nextPath) {
      window.history.pushState({}, "", nextPath);
    }
    setCursorHistory([]);
    void controller.setScope(nextScope, pathId);
  };

  const overview = state.overview;
  const coverage = overview?.coverage ?? null;
  const clusters = useMemo(() => overview?.clusters ?? [], [overview]);
  const nodes = useMemo(() => overview?.nodes ?? [], [overview]);
  const topologyPaths = useMemo(() => overview?.paths ?? [], [overview]);
  const tableItems = useMemo(() => state.paths?.items ?? [], [state.paths]);

  const clusterNameById = useMemo(() => {
    const map = new Map<string, string>();
    for (const item of clusters) {
      map.set(item.id, item.name || item.id);
    }
    return map;
  }, [clusters]);

  const filteredTableItems = useMemo(() => {
    const keyword = searchText.trim().toLowerCase();
    if (!keyword) return tableItems;
    return tableItems.filter((item) => {
      const haystack = [
        item.pathId,
        item.source.name,
        item.source.uid,
        item.source.clusterId,
        clusterNameById.get(item.source.clusterId) ?? "",
        item.destination.name,
        item.destination.uid,
        item.destination.clusterId,
        clusterNameById.get(item.destination.clusterId) ?? "",
      ]
        .join(" ")
        .toLowerCase();
      return haystack.includes(keyword);
    });
  }, [tableItems, searchText, clusterNameById]);

  const selectedPath: NetworkPathSummary | null = useMemo(() => {
    if (!state.selectedPathId) return null;
    return (
      tableItems.find((item) => item.pathId === state.selectedPathId) ??
      topologyPaths.find((item) => item.pathId === state.selectedPathId) ??
      null
    );
  }, [state.selectedPathId, tableItems, topologyPaths]);

  const isGlobalTopology = !state.scope.cluster && !state.scope.node;
  const denseGlobalTopology =
    isGlobalTopology &&
    shouldUseDenseGlobalTopology(nodes.length, topologyPaths.length);
  const anomalousPaths = useMemo(
    () =>
      topologyPaths
        .filter(isAnomalousPath)
        .sort((left, right) => left.pathId.localeCompare(right.pathId)),
    [topologyPaths],
  );

  const handleLocateAnomaly = () => {
    if (anomalousPaths.length === 0) return;
    const target =
      anomalousPaths[anomalyCursorRef.current % anomalousPaths.length];
    anomalyCursorRef.current += 1;
    if (isGlobalTopology) {
      syncScope({ cluster: target.source.clusterId, node: "" }, target.pathId);
    } else {
      void controller.selectPath(target.pathId);
    }
  };

  const handleSort = (column: NetworkPathsSort) => {
    const nextOrder =
      state.tableQuery.sort === column && state.tableQuery.order === "asc"
        ? "desc"
        : "asc";
    setCursorHistory([]);
    void controller.setTableQuery({ sort: column, order: nextOrder });
  };

  const handleNextPage = () => {
    const nextCursor = state.paths?.nextCursor;
    if (!nextCursor) return;
    setCursorHistory((prev) => [...prev, state.tableQuery.cursor]);
    void controller.setTableQuery({ cursor: nextCursor });
  };

  const handlePrevPage = () => {
    if (cursorHistory.length === 0) return;
    const previousCursor = cursorHistory[cursorHistory.length - 1];
    setCursorHistory((prev) => prev.slice(0, -1));
    void controller.setTableQuery({ cursor: previousCursor });
  };

  if (
    shouldShowRegistryFallback({
      disabled: state.disabled,
      errorStatus: state.error?.status ?? null,
    })
  ) {
    return (
      <div className="page-content resource-page network-observability-page">
        <header className="netobs-head">
          <div className="netobs-title-group">
            <h1>{zh ? "网络观测" : "Network Observability"}</h1>
          </div>
        </header>
        <section className="netobs-panel" role="status" aria-live="polite">
          <h2>{zh ? "观测接口未启用" : "Observability API is off"}</h2>
          <p className="muted">
            {zh
              ? "网络观测接口返回 HTTP 404。下面展示当前管理员权限下已经登记的集群、节点和 Agent 管理关系。这不是业务线路，采集状态为暂无采集。"
              : "The network observability API returned HTTP 404. Registered clusters, nodes, and Agent management relationships are shown under the current administrator permission. These are not business paths, and collection is unavailable."}
          </p>
        </section>
        <RegistryTopologyView
          zh={zh}
          scope={state.scope}
          onScope={(next) => syncScope(next)}
          onRetry={() => void controller.retryAfterDisabled()}
        />
        <section
          className="netobs-panel"
          aria-labelledby="netobs-paths-heading"
        >
          <div className="netobs-panel-head">
            <div className="netobs-panel-title">
              <h2 id="netobs-paths-heading">
                {zh ? "路径指标" : "Path Metrics"}
              </h2>
              <span className="netobs-pill" data-collection="none">
                {zh ? "暂无采集" : "No collection"}
              </span>
            </div>
          </div>
          <div className="netobs-table-scroll">
            <table className="netobs-table">
              <thead>
                <tr>
                  <th scope="col">
                    {zh ? "源 → 目的" : "Source → Destination"}
                  </th>
                  <th scope="col">{zh ? "链路" : "Transport"}</th>
                  <th scope="col">{zh ? "状态" : "State"}</th>
                  <th scope="col">{zh ? "探测" : "Probe"}</th>
                  <th scope="col">{zh ? "业务" : "Business"}</th>
                  <th scope="col">{zh ? "上行 / 下行" : "Up / Down"}</th>
                  <th scope="col">{zh ? "无应答率" : "No Reply Rate"}</th>
                  <th scope="col">RTT P95</th>
                  <th scope="col">{zh ? "建连 P95" : "Connect P95"}</th>
                  <th scope="col">{zh ? "更新时间" : "Updated"}</th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td colSpan={10}>
                    {zh ? "暂无业务线路" : "No business paths"}
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <p className="netobs-empty-state">
            {zh
              ? "采集状态：暂无采集。未列出业务线路。"
              : "Collection status: none. No business paths are listed."}
          </p>
          <div className="netobs-pagination">
            <button type="button" className="netobs-btn" disabled>
              {zh ? "上一页" : "Previous"}
            </button>
            <button type="button" className="netobs-btn" disabled>
              {zh ? "下一页" : "Next"}
            </button>
          </div>
        </section>
      </div>
    );
  }

  const statusDotTone: NetworkTone = state.error
    ? "bad"
    : state.paused || state.hidden
      ? "muted"
      : "good";

  const liveStatusText = state.hidden
    ? zh
      ? "页面隐藏 · 轮询已暂停"
      : "Tab hidden · Polling paused"
    : state.paused
      ? zh
        ? "已暂停自动刷新"
        : "Auto-refresh paused"
      : state.refreshing
        ? zh
          ? "正在刷新快照…"
          : "Refreshing snapshot…"
        : zh
          ? "实时数据 · 每 5 秒串行刷新"
          : "Live · 5s serial refresh";

  const selectedNodeLabel = state.scope.node
    ? (nodes.find((item) => item.uid === state.scope.node)?.name ??
      state.scope.node)
    : "";

  return (
    <div className="page-content resource-page network-observability-page">
      <header className="netobs-head">
        <div className="netobs-title-group">
          <div className="netobs-eyebrow">
            <Activity size={14} />
            <span>
              {zh ? "集群管理 · 实时观测" : "Clusters · Live Telemetry"}
            </span>
          </div>
          <h1>{zh ? "网络观测" : "Network Observability"}</h1>
        </div>
        <div className="netobs-status-bar">
          <span className={`netobs-dot netobs-dot-${statusDotTone}`} />
          <span className="netobs-status-text">{liveStatusText}</span>
          {overview?.snapshotId && (
            <span
              className="netobs-pill netobs-mono"
              title={overview.snapshotId}
            >
              {zh ? "快照" : "Snapshot"} {formatUtcClock(overview.serverTime)}
            </span>
          )}
          {state.staleRefresh.count > 0 && (
            <span className="netobs-pill netobs-pill-warn">
              {zh
                ? `已自动刷新过期快照 (${state.staleRefresh.count})`
                : `Stale snapshot refreshed (${state.staleRefresh.count})`}
            </span>
          )}
          <button
            type="button"
            className="netobs-btn"
            onClick={() => controller.setPaused(!state.paused)}
          >
            {state.paused ? <Play size={14} /> : <Pause size={14} />}
            <span>
              {state.paused ? (zh ? "恢复" : "Resume") : zh ? "暂停" : "Pause"}
            </span>
          </button>
          <button
            type="button"
            className="netobs-btn"
            onClick={() => void controller.refreshNow()}
            disabled={state.loading}
          >
            <RefreshCw
              size={14}
              className={state.refreshing ? "netobs-spin" : ""}
            />
            <span>{zh ? "立即刷新" : "Refresh"}</span>
          </button>
        </div>
      </header>

      {state.error && (
        <div className="netobs-error-banner" role="alert">
          <div className="netobs-error-main">
            <AlertTriangle size={16} />
            <div>
              <strong>
                {state.error.kind === "unavailable"
                  ? zh
                    ? "观测依赖暂时不可用 (HTTP 503)"
                    : "Telemetry dependency unavailable (HTTP 503)"
                  : state.error.kind === "stale_snapshot"
                    ? zh
                      ? "快照已过期 (HTTP 409)"
                      : "Snapshot expired (HTTP 409)"
                    : zh
                      ? "网络观测数据拉取失败"
                      : "Failed to load network observability data"}
              </strong>
              <p>
                {state.error.message}
                {overview
                  ? zh
                    ? " · 当前保留最后一次有效快照。"
                    : " · Retaining last good snapshot."
                  : ""}
              </p>
            </div>
          </div>
          <button
            type="button"
            className="netobs-btn netobs-btn-primary"
            onClick={() => void controller.refreshNow()}
          >
            <RotateCcw size={14} />
            <span>{zh ? "重试" : "Retry"}</span>
          </button>
        </div>
      )}

      <section
        className="netobs-scope-bar"
        aria-label={zh ? "观测范围与覆盖层" : "Scope and overlays"}
      >
        <div className="netobs-scope-controls">
          <label className="netobs-field">
            <span>{zh ? "集群范围" : "Cluster"}</span>
            <select
              aria-label={zh ? "集群范围" : "Cluster scope"}
              value={state.scope.cluster}
              onChange={(event) =>
                syncScope({
                  cluster: event.target.value,
                  node: state.scope.node,
                })
              }
            >
              <option value="">{zh ? "全部集群" : "All clusters"}</option>
              {clusters.map((cluster) => (
                <option key={cluster.id} value={cluster.id}>
                  {cluster.name || cluster.id}
                </option>
              ))}
            </select>
          </label>

          <label className="netobs-field">
            <span>{zh ? "节点范围" : "Node"}</span>
            <select
              aria-label={zh ? "节点范围" : "Node scope"}
              value={state.scope.node}
              disabled={nodes.length === 0}
              onChange={(event) =>
                syncScope({
                  cluster: state.scope.cluster,
                  node: event.target.value,
                })
              }
            >
              <option value="">{zh ? "全部节点" : "All nodes"}</option>
              {nodes.map((node) => (
                <option key={node.uid} value={node.uid}>
                  {node.name} ({node.clusterId})
                </option>
              ))}
            </select>
          </label>

          {(state.scope.cluster || state.scope.node) && (
            <button
              type="button"
              className="netobs-btn"
              onClick={() => syncScope({ cluster: "", node: "" })}
            >
              {zh ? "返回全局" : "Back to Global"}
            </button>
          )}
        </div>

        <div
          className="netobs-overlay-controls"
          role="group"
          aria-label={zh ? "独立数据覆盖层" : "Independent data overlays"}
        >
          <button
            type="button"
            className={`netobs-toggle ${state.overlays.diagnostic ? "active" : ""}`}
            aria-pressed={state.overlays.diagnostic}
            onClick={() => controller.toggleOverlay("diagnostic")}
          >
            {state.overlays.diagnostic ? (
              <Eye size={14} />
            ) : (
              <EyeOff size={14} />
            )}
            <span>{zh ? "诊断覆盖层" : "Diagnostic Overlay"}</span>
          </button>
          <button
            type="button"
            className={`netobs-toggle ${state.overlays.business ? "active" : ""}`}
            aria-pressed={state.overlays.business}
            onClick={() => controller.toggleOverlay("business")}
          >
            {state.overlays.business ? <Eye size={14} /> : <EyeOff size={14} />}
            <span>{zh ? "业务覆盖层" : "Business Overlay"}</span>
          </button>
        </div>
      </section>

      <p className="netobs-scope-caption">
        {state.scope.cluster || state.scope.node
          ? zh
            ? `当前范围：${[state.scope.cluster ? `集群 ${clusterNameById.get(state.scope.cluster) ?? state.scope.cluster}` : "", selectedNodeLabel ? `节点 ${selectedNodeLabel}` : ""].filter(Boolean).join(" + ")} · 摘要、拓扑与路径表共用同一快照`
            : `Scope: ${[state.scope.cluster ? `Cluster ${clusterNameById.get(state.scope.cluster) ?? state.scope.cluster}` : "", selectedNodeLabel ? `Node ${selectedNodeLabel}` : ""].filter(Boolean).join(" + ")} · Shared across summary, topology, and table`
          : zh
            ? "当前范围：全部集群 · 摘要、拓扑与路径表共用同一快照"
            : "Scope: All clusters · Shared across summary, topology, and table"}
      </p>

      <section
        className="netobs-kpis"
        aria-label={zh ? "观测摘要" : "Observability Summary"}
      >
        <div className="netobs-tile">
          <span className="netobs-tile-label">
            {zh ? "登记节点" : "Registered Nodes"}
          </span>
          <strong className="netobs-mono">
            {coverage ? coverage.registeredNodes : "—"}
          </strong>
          <small>
            {state.scope.cluster
              ? zh
                ? "当前所选集群"
                : "Selected cluster"
              : zh
                ? `${clusters.length} 个集群`
                : `${clusters.length} clusters`}
          </small>
        </div>

        <div
          className={`netobs-tile ${!state.overlays.diagnostic ? "netobs-tile-muted" : ""}`}
        >
          <span className="netobs-tile-label">
            {zh ? "探测覆盖" : "Probe Coverage"}
          </span>
          <strong className="netobs-mono">
            {coverage
              ? `${coverage.freshProbes} / ${coverage.configuredProbes}`
              : "—"}
          </strong>
          <small>
            {!state.overlays.diagnostic
              ? zh
                ? "诊断覆盖层已隐藏"
                : "Diagnostic overlay hidden"
              : coverage?.probeUpdatedAt
                ? zh
                  ? `新鲜 / 已配置 · 更新 ${formatUtcClock(coverage.probeUpdatedAt)}`
                  : `Fresh / configured · ${formatUtcClock(coverage.probeUpdatedAt)}`
                : zh
                  ? "暂无新鲜探测"
                  : "No fresh probe yet"}
          </small>
        </div>

        <div
          className={`netobs-tile ${!state.overlays.business ? "netobs-tile-muted" : ""}`}
        >
          <span className="netobs-tile-label">
            {zh ? "业务采集覆盖" : "Business Coverage"}
          </span>
          <strong className="netobs-mono">
            {coverage
              ? `${coverage.freshBusinessPaths} / ${coverage.expectedBusinessPaths}`
              : "—"}
          </strong>
          <small>
            {zh
              ? "业务覆盖仅包含已配置路径"
              : "Business coverage includes only configured paths"}
          </small>
          <small>
            {!state.overlays.business
              ? zh
                ? "业务覆盖层已隐藏"
                : "Business overlay hidden"
              : coverage?.businessUpdatedAt
                ? zh
                  ? `有效新鲜 / 预期 · 更新 ${formatUtcClock(coverage.businessUpdatedAt)}`
                  : `Fresh valid / expected · ${formatUtcClock(coverage.businessUpdatedAt)}`
                : zh
                  ? "暂无有效业务读数"
                  : "No fresh business reading"}
          </small>
        </div>

        <button
          type="button"
          className="netobs-tile netobs-tile-button"
          disabled={!coverage || coverage.anomalies === 0}
          onClick={handleLocateAnomaly}
        >
          <span className="netobs-tile-label">
            {zh ? "异常路径" : "Anomalous Paths"}
          </span>
          <strong
            className={`netobs-mono ${coverage && coverage.anomalies > 0 ? "netobs-text-warn" : ""}`}
          >
            {coverage ? coverage.anomalies : "—"}
          </strong>
          <small>
            {zh
              ? "新鲜探测降级、超时或不可达 · 点击定位"
              : "Fresh degraded, timeout or unreachable · Click to locate"}
          </small>
        </button>

        <div
          className={`netobs-tile ${!state.overlays.business ? "netobs-tile-muted" : ""}`}
        >
          <span className="netobs-tile-label">
            {zh ? "业务转发速率" : "Business Forwarding Rate"}
          </span>
          <strong className="netobs-mono">
            {state.overlays.business && coverage
              ? `${formatRateMbps(coverage.businessRateBps)} Mbps`
              : "—"}
          </strong>
          <small>
            {!state.overlays.business
              ? zh
                ? "业务覆盖层已隐藏"
                : "Business overlay hidden"
              : coverage && coverage.freshBusinessPaths > 0
                ? zh
                  ? `${coverage.freshBusinessPaths} 条有效路径 · 完整窗口之和`
                  : `${coverage.freshBusinessPaths} valid paths · complete window sum`
                : zh
                  ? "暂无有效业务窗口"
                  : "No valid business window"}
          </small>
        </div>
      </section>

      <div className="netobs-topology-layout">
        <section
          className="netobs-panel"
          aria-labelledby="netobs-topology-heading"
        >
          <div className="netobs-panel-head">
            <div className="netobs-panel-title">
              <h2 id="netobs-topology-heading">
                {zh ? "路径拓扑" : "Path Topology"}
              </h2>
              <span className="netobs-pill">
                {isGlobalTopology
                  ? zh
                    ? "全部分区"
                    : "All partitions"
                  : zh
                    ? "节点矩阵"
                    : "Node matrix"}
              </span>
            </div>
            <div
              className="netobs-map-tools"
              role="group"
              aria-label={zh ? "拓扑连线指标" : "Topology edge metric"}
            >
              {(
                [
                  { id: "rtt", zh: "RTT P95", en: "RTT P95" },
                  { id: "rate", zh: "业务速率", en: "Business Rate" },
                  { id: "loss", zh: "无应答率", en: "No Reply Rate" },
                ] as const
              ).map((option) => (
                <button
                  key={option.id}
                  type="button"
                  className={`netobs-seg-btn ${mapMetric === option.id ? "active" : ""}`}
                  aria-pressed={mapMetric === option.id}
                  onClick={() => setMapMetric(option.id)}
                >
                  {zh ? option.zh : option.en}
                </button>
              ))}
              <button
                type="button"
                className="netobs-btn"
                disabled={anomalousPaths.length === 0}
                onClick={handleLocateAnomaly}
              >
                {zh ? "定位异常" : "Locate Anomaly"}
              </button>
            </div>
          </div>

          <p className="netobs-topology-caption">
            {zh
              ? "按集群分区。同一集群内是有向 TCP，跨集群经过逻辑 SSH 中继。选中一条线路时同时给出反向读数。只有新鲜且非零的业务流量会流动，暂停或减少动效时停止。"
              : "Partitions follow clusters. Same-cluster links are directed TCP, and cross-cluster links use a logical SSH relay. Selecting a path also shows the reverse reading. Motion runs only for fresh, non-zero business traffic, and pauses with the control or reduced motion."}
          </p>

          {overview?.topologyTruncated ? (
            <div className="netobs-legend-row">
              <span className="netobs-help-text netobs-text-warn">
                {zh
                  ? "拓扑仅绘制最优先的 400 条路径；其余路径可在下方路径列表翻页查看"
                  : "Topology draws only the top 400 prioritized paths; page through the path list below to inspect the rest"}
              </span>
            </div>
          ) : null}

          {state.loading && !overview ? (
            <p className="netobs-empty-state">
              {zh ? "正在加载拓扑快照…" : "Loading topology snapshot…"}
            </p>
          ) : overview && isGlobalTopology && denseGlobalTopology ? (
            <Topology
              zh={zh}
              clusters={clusters}
              nodes={nodes}
              paths={topologyPaths}
              scope={state.scope}
              metric={mapMetric}
              overlays={state.overlays}
              selectedPathId={state.selectedPathId}
              onScope={syncScope}
              onPath={(pathId) => void controller.selectPath(pathId)}
            />
          ) : overview && isGlobalTopology ? (
            <LiveTopology
              zh={zh}
              clusters={clusters}
              nodes={nodes}
              paths={topologyPaths}
              scope={state.scope}
              paused={state.paused || state.hidden}
              showBusiness={state.overlays.business}
              showDiagnostic={state.overlays.diagnostic}
              selectedPathId={state.selectedPathId}
              onScope={syncScope}
              onSelect={(pathId) => void controller.selectPath(pathId)}
            />
          ) : overview ? (
            <Topology
              zh={zh}
              clusters={clusters}
              nodes={nodes}
              paths={topologyPaths}
              scope={state.scope}
              metric={mapMetric}
              overlays={state.overlays}
              selectedPathId={state.selectedPathId}
              onScope={syncScope}
              onPath={(pathId) => void controller.selectPath(pathId)}
            />
          ) : (
            <p className="netobs-empty-state">
              {zh
                ? "当前范围暂无拓扑路径"
                : "No topology paths in current scope"}
            </p>
          )}
        </section>
        <PathDetail
          lang={lang}
          selectedPath={selectedPath}
          samples={
            state.samples?.pathId === state.selectedPathId
              ? state.samples
              : null
          }
          overlays={state.overlays}
          serverTime={overview?.serverTime}
          rangeSeconds={state.rangeSeconds}
          onRange={(range) => void controller.setRangeSeconds(range)}
        />
      </div>

      <section className="netobs-panel" aria-labelledby="netobs-paths-heading">
        <div className="netobs-panel-head">
          <div className="netobs-panel-title">
            <h2 id="netobs-paths-heading">
              {zh ? "路径指标" : "Path Metrics"}
            </h2>
            <span className="netobs-pill netobs-mono">
              {state.paths
                ? `${filteredTableItems.length} / ${state.paths.total}`
                : "0"}
            </span>
          </div>
          <div className="netobs-table-filters">
            <div className="netobs-search-box">
              <Search size={14} />
              <input
                type="search"
                value={searchText}
                onChange={(event) => setSearchText(event.target.value)}
                placeholder={
                  zh ? "过滤节点名 / UID / 集群" : "Filter node / UID / cluster"
                }
                aria-label={zh ? "过滤路径" : "Filter paths"}
              />
            </div>

            <select
              aria-label={zh ? "链路类型" : "Transport"}
              value={state.tableQuery.transport}
              onChange={(event) => {
                setCursorHistory([]);
                void controller.setTableQuery({
                  transport: event.target.value as NetworkTransport | "",
                });
              }}
            >
              <option value="">{zh ? "全部链路" : "All transports"}</option>
              <option value="ssh_relay">{zh ? "SSH 中继" : "SSH Relay"}</option>
              <option value="direct_tcp">
                {zh ? "TCP 直连" : "Direct TCP"}
              </option>
            </select>

            <select
              aria-label={zh ? "探测状态" : "Probe state"}
              value={state.tableQuery.state}
              onChange={(event) => {
                setCursorHistory([]);
                const option = PROBE_STATE_OPTIONS.find(
                  ({ value }) => value === event.target.value,
                );
                if (option)
                  void controller.setTableQuery({ state: option.value });
              }}
            >
              {PROBE_STATE_OPTIONS.map((option) => (
                <option key={option.value} value={option.value}>
                  {zh ? option.zh : option.en}
                </option>
              ))}
            </select>

            <select
              aria-label={zh ? "源节点" : "Source node"}
              value={state.tableQuery.source}
              onChange={(event) => {
                setCursorHistory([]);
                void controller.setTableQuery({ source: event.target.value });
              }}
            >
              <option value="">{zh ? "全部源节点" : "All sources"}</option>
              {nodes.map((node) => (
                <option key={node.uid} value={node.uid}>
                  {node.name} ({node.clusterId})
                </option>
              ))}
            </select>

            <select
              aria-label={zh ? "目的节点" : "Destination node"}
              value={state.tableQuery.destination}
              onChange={(event) => {
                setCursorHistory([]);
                void controller.setTableQuery({
                  destination: event.target.value,
                });
              }}
            >
              <option value="">
                {zh ? "全部目的节点" : "All destinations"}
              </option>
              {nodes.map((node) => (
                <option key={node.uid} value={node.uid}>
                  {node.name} ({node.clusterId})
                </option>
              ))}
            </select>
          </div>
        </div>

        <div className="netobs-table-scroll">
          <table className="netobs-table">
            <thead>
              <tr>
                <th scope="col">{zh ? "源 → 目的" : "Source → Destination"}</th>
                <th scope="col">{zh ? "链路" : "Transport"}</th>
                <th scope="col">
                  <button
                    type="button"
                    className="netobs-sort-btn"
                    onClick={() => handleSort("state")}
                  >
                    <span>{zh ? "状态" : "State"}</span>
                    <ArrowUpDown size={12} />
                  </button>
                </th>
                <th
                  scope="col"
                  title={zh ? "诊断新鲜度" : "Diagnostic freshness"}
                >
                  {zh ? "探测" : "Probe"}
                </th>
                <th
                  scope="col"
                  title={zh ? "业务新鲜度" : "Business freshness"}
                >
                  {zh ? "业务" : "Business"}
                </th>
                <th scope="col">
                  <button
                    type="button"
                    className="netobs-sort-btn"
                    onClick={() => handleSort("upBps")}
                  >
                    <span>{zh ? "上行 / 下行" : "Up / Down"}</span>
                    <ArrowUpDown size={12} />
                  </button>
                </th>
                <th scope="col">
                  <button
                    type="button"
                    className="netobs-sort-btn"
                    onClick={() => handleSort("noReplyRate")}
                  >
                    <span>{zh ? "无应答率" : "No Reply Rate"}</span>
                    <ArrowUpDown size={12} />
                  </button>
                </th>
                <th scope="col">
                  <button
                    type="button"
                    className="netobs-sort-btn"
                    onClick={() => handleSort("rttP95Ms")}
                  >
                    <span>RTT P95</span>
                    <ArrowUpDown size={12} />
                  </button>
                </th>
                <th scope="col" className="netobs-mono">
                  {zh ? "建连 P95" : "Connect P95"}
                </th>
                <th scope="col">
                  <button
                    type="button"
                    className="netobs-sort-btn"
                    onClick={() => handleSort("updatedAt")}
                  >
                    <span>{zh ? "更新时间" : "Updated"}</span>
                    <ArrowUpDown size={12} />
                  </button>
                </th>
              </tr>
            </thead>
            <tbody>
              {filteredTableItems.map((item) => {
                const status = classifyPathStatus(item, lang);
                const probeBadge = describeSourceState(item.probe?.state, lang);
                const businessBadge = describeSourceState(
                  item.business?.state,
                  lang,
                );
                const isSelected = item.pathId === state.selectedPathId;
                const latestUpdated =
                  item.probe?.lastUpdatedAt ?? item.business?.lastUpdatedAt;
                return (
                  <tr
                    key={item.pathId}
                    className={isSelected ? "selected" : ""}
                    onClick={() => void controller.selectPath(item.pathId)}
                  >
                    <td>
                      <div className="netobs-path-cell">
                        <button
                          type="button"
                          className="netobs-path-button netobs-mono"
                          aria-pressed={isSelected}
                        >
                          {item.source.name} → {item.destination.name}
                        </button>
                        <small>
                          {clusterNameById.get(item.source.clusterId) ??
                            item.source.clusterId}{" "}
                          →{" "}
                          {clusterNameById.get(item.destination.clusterId) ??
                            item.destination.clusterId}
                        </small>
                      </div>
                    </td>
                    <td>
                      <span className="netobs-pill">
                        {formatTransport(item.transport, zh)}
                      </span>
                    </td>
                    <td>
                      <span
                        className={`netobs-chip netobs-chip-${status.tone}`}
                        title={status.hint}
                      >
                        {status.label}
                      </span>
                    </td>
                    {(
                      [
                        {
                          key: "diagnostic",
                          enabled: item.probeConfigured,
                          sample: item.probe,
                          badge: probeBadge,
                          label: zh ? "诊断" : "Diagnostic",
                        },
                        {
                          key: "business",
                          enabled: item.businessExpected,
                          sample: item.business,
                          badge: businessBadge,
                          label: zh ? "业务" : "Business",
                        },
                      ] as const
                    ).map(({ key, enabled, sample, badge, label }) => {
                      const freshness = !state.overlays[key]
                        ? zh
                          ? "已隐藏"
                          : "Overlay hidden"
                        : !enabled
                          ? zh
                            ? "未配置"
                            : "Unconfigured"
                          : `${badge.label} · ${formatAge(sample?.lastUpdatedAt, overview?.serverTime, lang)}`;
                      const tone =
                        state.overlays[key] && enabled ? badge.tone : "muted";
                      return (
                        <td key={key}>
                          <span
                            className={`netobs-dot netobs-dot-${tone}`}
                            role="img"
                            title={`${label} · ${freshness}`}
                            aria-label={`${label} · ${freshness}`}
                            data-freshness={
                              state.overlays[key] && enabled
                                ? (sample?.state ?? "missing")
                                : undefined
                            }
                          />
                        </td>
                      );
                    })}
                    <td className="netobs-mono">
                      {state.overlays.business
                        ? formatDirectionalRate(item.business)
                        : "—"}
                    </td>
                    <td className="netobs-mono">
                      {state.overlays.diagnostic
                        ? formatNoReplyRate(item.probe)
                        : "—"}
                    </td>
                    <td className="netobs-mono">
                      {state.overlays.diagnostic
                        ? formatRttMs(item.probe?.rttP95Ms)
                        : "—"}
                    </td>
                    <td className="netobs-mono">
                      {formatConnectP95Ms(item.probe?.connectP95Ms)}
                    </td>
                    <td className="netobs-mono">
                      {formatUtcClock(latestUpdated)}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>

        {filteredTableItems.length === 0 && (
          <p className="netobs-empty-state">
            {state.loading
              ? zh
                ? "正在加载路径列表…"
                : "Loading paths…"
              : zh
                ? "当前筛选条件没有匹配路径。"
                : "No paths match the current filters."}
          </p>
        )}

        {(cursorHistory.length > 0 || Boolean(state.paths?.nextCursor)) && (
          <div className="netobs-pagination">
            <button
              type="button"
              className="netobs-btn"
              disabled={cursorHistory.length === 0}
              onClick={handlePrevPage}
            >
              {zh ? "上一页" : "Previous"}
            </button>
            <button
              type="button"
              className="netobs-btn"
              disabled={!state.paths?.nextCursor}
              onClick={handleNextPage}
            >
              {zh ? "下一页" : "Next"}
            </button>
          </div>
        )}
      </section>
    </div>
  );
}

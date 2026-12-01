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
  WifiOff,
} from "lucide-react";
import {
  networkObservabilityApi,
  type NetworkObservabilityClient,
  type NetworkPathSummary,
  type NetworkPathsSort,
  type NetworkSampleRangeSeconds,
  type NetworkTransport,
} from "../api";
import type { Lang } from "../i18n";
import {
  aggregateMetricLabel,
  buildClusterTopology,
  buildNodeTopology,
  classifyPathStatus,
  createNetworkObservabilityController,
  describeSourceState,
  extractTrendSeries,
  formatAge,
  formatDirectionalRate,
  formatRateMbps,
  formatRttMs,
  formatTimeoutRate,
  formatUtcClock,
  formatWindowRange,
  isAnomalousPath,
  type NetworkMapMetric,
  type NetworkObservabilityState,
  type NetworkTone,
  type NetworkTrendMetric,
  type TrendSeriesPoint,
} from "../utils/networkObservability";
import {
  buildNetworkObservabilityPath,
  parseNetworkObservabilityScope,
  type NetworkObservabilityScope,
} from "../utils/route";

interface NetworkObservabilityPageProps {
  lang: Lang;
  api?: NetworkObservabilityClient;
  onDisabled?: () => void;
}

const TOPOLOGY_WIDTH = 880;
const TOPOLOGY_HEIGHT = 300;
const TREND_WIDTH = 820;
const TREND_HEIGHT = 176;

const PROBE_STATE_OPTIONS = [
  { value: "", zh: "全部探测状态", en: "All probe states" },
  { value: "timeout", zh: "超时", en: "Timeout" },
  { value: "degraded", zh: "降级", en: "Degraded" },
  { value: "healthy", zh: "正常", en: "Healthy" },
  { value: "queued", zh: "排队中", en: "Queued" },
  { value: "insufficient_samples", zh: "样本不足", en: "Low samples" },
  { value: "unconfigured", zh: "未配置", en: "Unconfigured" },
  { value: "unsupported", zh: "不支持", en: "Unsupported" },
  { value: "unknown", zh: "未知", en: "Unknown" },
];

function quadMidpoint(
  x1: number,
  y1: number,
  cx: number,
  cy: number,
  x2: number,
  y2: number,
) {
  return {
    x: 0.25 * x1 + 0.5 * cx + 0.25 * x2,
    y: 0.25 * y1 + 0.5 * cy + 0.25 * y2,
  };
}

function toneStrokeClass(tone: NetworkTone): string {
  return `netobs-tone-${tone}`;
}

function formatTransport(transport: NetworkTransport, zh: boolean): string {
  return transport === "ssh_relay"
    ? zh
      ? "SSH 中继"
      : "SSH Relay"
    : zh
      ? "TCP 直连"
      : "Direct TCP";
}

function formatOnline(online: boolean | null, zh: boolean): string {
  if (online === true) return zh ? "在线" : "Online";
  if (online === false) return zh ? "离线" : "Offline";
  return zh ? "未知" : "Unknown";
}

function buildTrendSegments(
  points: TrendSeriesPoint[],
  maxValue: number,
  x0: number,
  x1: number,
  y0: number,
  y1: number,
) {
  const segments: { path: string; stale: boolean }[] = [];
  const step = points.length > 1 ? (x1 - x0) / (points.length - 1) : 0;
  let currentPath = "";
  let currentStale = false;
  let hasPrevious = false;

  points.forEach((point, index) => {
    if (point.value == null) {
      if (currentPath) {
        segments.push({ path: currentPath, stale: currentStale });
        currentPath = "";
      }
      hasPrevious = false;
      return;
    }
    const coordX = points.length === 1 ? (x0 + x1) / 2 : x0 + step * index;
    const ratio =
      maxValue > 0 ? Math.min(1, Math.max(0, point.value / maxValue)) : 0;
    const coordY = y1 - (y1 - y0) * ratio;
    if (!hasPrevious) {
      currentPath = `M ${coordX.toFixed(1)} ${coordY.toFixed(1)}`;
      currentStale = point.stale;
      hasPrevious = true;
    } else if (point.stale !== currentStale) {
      currentPath += ` L ${coordX.toFixed(1)} ${coordY.toFixed(1)}`;
      segments.push({ path: currentPath, stale: currentStale });
      currentPath = `M ${coordX.toFixed(1)} ${coordY.toFixed(1)}`;
      currentStale = point.stale;
    } else {
      currentPath += ` L ${coordX.toFixed(1)} ${coordY.toFixed(1)}`;
    }
  });

  if (currentPath) {
    segments.push({ path: currentPath, stale: currentStale });
  }
  return segments;
}

export function NetworkObservabilityPage({
  lang,
  api = networkObservabilityApi,
  onDisabled,
}: NetworkObservabilityPageProps) {
  const zh = lang === "zh";
  const [mapMetric, setMapMetric] = useState<NetworkMapMetric>("rtt");
  const [trendMetric, setTrendMetric] = useState<NetworkTrendMetric>("rtt");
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
      controller.dispose();
      controllerRef.current = null;
    };
  }, [controller]);

  const syncScope = (nextScope: NetworkObservabilityScope) => {
    const nextPath = buildNetworkObservabilityPath(nextScope);
    if (window.location.pathname + window.location.search !== nextPath) {
      window.history.pushState({}, "", nextPath);
    }
    setCursorHistory([]);
    void controller.setScope(nextScope);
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
  const clusterTopology = useMemo(
    () =>
      isGlobalTopology
        ? buildClusterTopology(
            clusters,
            nodes,
            topologyPaths,
            TOPOLOGY_WIDTH,
            TOPOLOGY_HEIGHT,
          )
        : null,
    [isGlobalTopology, clusters, nodes, topologyPaths],
  );
  const nodeTopology = useMemo(
    () =>
      !isGlobalTopology
        ? buildNodeTopology(
            nodes,
            topologyPaths,
            TOPOLOGY_WIDTH,
            TOPOLOGY_HEIGHT,
          )
        : null,
    [isGlobalTopology, nodes, topologyPaths],
  );

  const anomalousPaths = useMemo(
    () =>
      topologyPaths
        .filter(isAnomalousPath)
        .sort((left, right) => left.pathId.localeCompare(right.pathId)),
    [topologyPaths],
  );

  const trendSeries = useMemo(
    () => extractTrendSeries(state.samples?.points ?? [], trendMetric),
    [state.samples, trendMetric],
  );

  const handleLocateAnomaly = () => {
    if (anomalousPaths.length === 0) return;
    const target =
      anomalousPaths[anomalyCursorRef.current % anomalousPaths.length];
    anomalyCursorRef.current += 1;
    if (isGlobalTopology) {
      syncScope({ cluster: target.source.clusterId, node: "" });
    }
    void controller.selectPath(target.pathId);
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

  if (state.disabled) {
    return (
      <div className="page-content resource-page network-observability-page">
        <section
          className="netobs-panel netobs-disabled-card"
          role="status"
          aria-live="polite"
        >
          <div className="netobs-disabled-icon">
            <WifiOff size={28} />
          </div>
          <h2>
            {zh ? "网络观测功能未启用" : "Network Observability Is Disabled"}
          </h2>
          <p className="muted">
            {zh
              ? "当前控制面未开启网络观测只读接口（HTTP 404）。如需启用，请在控制面配置 --network-observability 并连接 PostgreSQL。"
              : "The control plane returned HTTP 404 for the network observability endpoints. Enable --network-observability with PostgreSQL on the control plane to activate this view."}
          </p>
          <div className="netobs-actions-row">
            <button
              type="button"
              className="netobs-btn netobs-btn-primary"
              onClick={() => void controller.retryAfterDisabled()}
            >
              <RefreshCw size={14} />
              <span>{zh ? "重新检测" : "Check Again"}</span>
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

  const trendUnit =
    trendMetric === "rtt" ? " ms" : trendMetric === "loss" ? "%" : " Mbps";

  const trendX0 = 64;
  const trendX1 = TREND_WIDTH - 16;
  const trendY0 = 16;
  const trendY1 = TREND_HEIGHT - 28;
  const trendSegments =
    trendSeries.hasValues && trendSeries.maxValue != null
      ? buildTrendSegments(
          trendSeries.points,
          trendSeries.maxValue,
          trendX0,
          trendX1,
          trendY0,
          trendY1,
        )
      : [];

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
              ? "新鲜探测降级或超时 · 点击定位"
              : "Fresh degraded or timeout · Click to locate"}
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
                  ? "集群聚合视图"
                  : "Cluster Aggregate"
                : zh
                  ? "节点下钻视图"
                  : "Node Drill-down"}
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
                { id: "loss", zh: "应答缺失", en: "Timeout Rate" },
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

        <div className="netobs-legend-row">
          <div className="netobs-legend">
            <span className="netobs-text-good">
              ● {zh ? "正常" : "Healthy"}
            </span>
            <span className="netobs-text-warn">
              ● {zh ? "降级" : "Degraded"}
            </span>
            <span className="netobs-text-bad">● {zh ? "超时" : "Timeout"}</span>
            <span className="netobs-text-muted">
              ╍{" "}
              {zh
                ? "过期 / 未测 / 离线 / 不支持"
                : "Stale / Unmeasured / Offline / Unsupported"}
            </span>
          </div>
          <span className="netobs-help-text">
            {isGlobalTopology
              ? zh
                ? "点击集群或连线可下钻到节点视图"
                : "Click a cluster or edge to drill down to nodes"
              : zh
                ? "点击节点切换节点范围，点击连线查看路径详情"
                : "Click a node to scope by UID, or click an edge for details"}
          </span>
        </div>

        {overview?.topologyTruncated ? (
          <div className="netobs-legend-row">
            <span className="netobs-help-text netobs-text-warn">
              {zh
                ? "拓扑仅绘制最优先的 400 条路径；其余路径可在下方路径列表翻页查看"
                : "Topology draws only the top 400 prioritized paths; page through the path list below to inspect the rest"}
            </span>
          </div>
        ) : null}

        <div className="netobs-graph-wrap">
          {state.loading && !overview ? (
            <div className="netobs-empty-state">
              {zh ? "正在加载拓扑快照…" : "Loading topology snapshot…"}
            </div>
          ) : topologyPaths.length === 0 && clusters.length === 0 ? (
            <div className="netobs-empty-state">
              {zh
                ? "当前范围暂无拓扑路径"
                : "No topology paths in current scope"}
            </div>
          ) : (
            <svg
              className="netobs-svg"
              viewBox={`0 0 ${TOPOLOGY_WIDTH} ${TOPOLOGY_HEIGHT}`}
              role="img"
              aria-label={zh ? "网络路径拓扑图" : "Network path topology"}
            >
              {isGlobalTopology &&
                clusterTopology?.edges.map((edge) => {
                  const pathD = edge.isLoop
                    ? `M ${edge.x1} ${edge.y1 - 18} C ${edge.x1 - 56} ${edge.y1 - 92}, ${edge.x1 + 56} ${edge.y1 - 92}, ${edge.x1} ${edge.y1 - 18}`
                    : `M ${edge.x1} ${edge.y1} Q ${edge.cx} ${edge.cy} ${edge.x2} ${edge.y2}`;
                  const labelPoint = edge.isLoop
                    ? { x: edge.x1, y: edge.y1 - 74 }
                    : quadMidpoint(
                        edge.x1,
                        edge.y1,
                        edge.cx,
                        edge.cy,
                        edge.x2,
                        edge.y2,
                      );
                  const metricText = aggregateMetricLabel(
                    edge.paths,
                    mapMetric,
                    state.overlays,
                  );
                  return (
                    <g
                      key={edge.id}
                      className="netobs-edge-group"
                      role="button"
                      tabIndex={0}
                      aria-label={`${edge.sourceClusterId} -> ${edge.destinationClusterId} (${edge.pathCount})`}
                      onClick={() => {
                        syncScope({
                          cluster: edge.worstPath.source.clusterId,
                          node: "",
                        });
                        void controller.selectPath(edge.worstPath.pathId);
                      }}
                      onKeyDown={(event) => {
                        if (event.key === "Enter" || event.key === " ") {
                          event.preventDefault();
                          syncScope({
                            cluster: edge.worstPath.source.clusterId,
                            node: "",
                          });
                          void controller.selectPath(edge.worstPath.pathId);
                        }
                      }}
                    >
                      <path
                        d={pathD}
                        className={`netobs-edge-path ${toneStrokeClass(edge.tone)} ${edge.dashed ? "dashed" : ""}`}
                      />
                      <g
                        transform={`translate(${labelPoint.x}, ${labelPoint.y})`}
                        className="netobs-edge-badge"
                      >
                        <rect
                          x={-44}
                          y={-11}
                          width={88}
                          height={22}
                          rx={11}
                          className={`netobs-badge-bg ${toneStrokeClass(edge.tone)}`}
                        />
                        <text
                          textAnchor="middle"
                          dy="0.35em"
                          className="netobs-badge-text"
                        >
                          {metricText}
                        </text>
                      </g>
                    </g>
                  );
                })}

              {isGlobalTopology &&
                clusterTopology?.nodes.map((clusterNode) => (
                  <g
                    key={clusterNode.id}
                    transform={`translate(${clusterNode.x}, ${clusterNode.y})`}
                    className="netobs-node-group"
                    role="button"
                    tabIndex={0}
                    aria-label={`${clusterNode.name} (${clusterNode.nodeCount})`}
                    onClick={() =>
                      syncScope({ cluster: clusterNode.id, node: "" })
                    }
                    onKeyDown={(event) => {
                      if (event.key === "Enter" || event.key === " ") {
                        event.preventDefault();
                        syncScope({ cluster: clusterNode.id, node: "" });
                      }
                    }}
                  >
                    <rect
                      x={-68}
                      y={-24}
                      width={136}
                      height={48}
                      rx={10}
                      className={`netobs-cluster-box ${toneStrokeClass(clusterNode.tone)}`}
                    />
                    <text
                      textAnchor="middle"
                      y={-4}
                      className="netobs-node-title"
                    >
                      {clusterNode.name}
                    </text>
                    <text
                      textAnchor="middle"
                      y={14}
                      className="netobs-node-sub"
                    >
                      {zh
                        ? `${clusterNode.nodeCount} 节点${clusterNode.anomalyCount > 0 ? ` · ${clusterNode.anomalyCount} 异常` : ""}`
                        : `${clusterNode.nodeCount} nodes${clusterNode.anomalyCount > 0 ? ` · ${clusterNode.anomalyCount} issues` : ""}`}
                    </text>
                  </g>
                ))}

              {!isGlobalTopology &&
                nodeTopology?.edges.map((edge) => {
                  const pathD = `M ${edge.x1} ${edge.y1} Q ${edge.cx} ${edge.cy} ${edge.x2} ${edge.y2}`;
                  const labelPoint = quadMidpoint(
                    edge.x1,
                    edge.y1,
                    edge.cx,
                    edge.cy,
                    edge.x2,
                    edge.y2,
                  );
                  const isSelected = edge.path.pathId === state.selectedPathId;
                  const metricText = aggregateMetricLabel(
                    [edge.path],
                    mapMetric,
                    state.overlays,
                  );
                  return (
                    <g
                      key={edge.id}
                      className={`netobs-edge-group ${isSelected ? "selected" : ""}`}
                      role="button"
                      tabIndex={0}
                      aria-label={`${edge.path.source.name} -> ${edge.path.destination.name}`}
                      onClick={() =>
                        void controller.selectPath(edge.path.pathId)
                      }
                      onKeyDown={(event) => {
                        if (event.key === "Enter" || event.key === " ") {
                          event.preventDefault();
                          void controller.selectPath(edge.path.pathId);
                        }
                      }}
                    >
                      <path
                        d={pathD}
                        className={`netobs-edge-path ${toneStrokeClass(edge.tone)} ${edge.dashed ? "dashed" : ""} ${isSelected ? "selected" : ""}`}
                      />
                      <g
                        transform={`translate(${labelPoint.x}, ${labelPoint.y})`}
                        className="netobs-edge-badge"
                      >
                        <rect
                          x={-42}
                          y={-10}
                          width={84}
                          height={20}
                          rx={10}
                          className={`netobs-badge-bg ${toneStrokeClass(edge.tone)} ${isSelected ? "selected" : ""}`}
                        />
                        <text
                          textAnchor="middle"
                          dy="0.35em"
                          className="netobs-badge-text"
                        >
                          {metricText}
                        </text>
                      </g>
                    </g>
                  );
                })}

              {!isGlobalTopology &&
                nodeTopology?.nodes.map((nodeItem) => {
                  const isScoped = state.scope.node === nodeItem.uid;
                  return (
                    <g
                      key={nodeItem.uid}
                      transform={`translate(${nodeItem.x}, ${nodeItem.y})`}
                      className={`netobs-node-group ${isScoped ? "selected" : ""}`}
                      role="button"
                      tabIndex={0}
                      aria-label={`${nodeItem.name} (${nodeItem.clusterId})`}
                      onClick={() =>
                        syncScope({
                          cluster: state.scope.cluster,
                          node: isScoped ? "" : nodeItem.uid,
                        })
                      }
                      onKeyDown={(event) => {
                        if (event.key === "Enter" || event.key === " ") {
                          event.preventDefault();
                          syncScope({
                            cluster: state.scope.cluster,
                            node: isScoped ? "" : nodeItem.uid,
                          });
                        }
                      }}
                    >
                      <rect
                        x={-58}
                        y={-20}
                        width={116}
                        height={40}
                        rx={8}
                        className={`netobs-cluster-box ${toneStrokeClass(nodeItem.tone)} ${isScoped ? "selected" : ""}`}
                      />
                      <text
                        textAnchor="middle"
                        y={-2}
                        className="netobs-node-title"
                      >
                        {nodeItem.name}
                      </text>
                      <text
                        textAnchor="middle"
                        y={13}
                        className="netobs-node-sub"
                      >
                        {nodeItem.clusterId}
                      </text>
                    </g>
                  );
                })}
            </svg>
          )}
        </div>

        {selectedPath && (
          <div className="netobs-readout">
            <div>
              <strong className="netobs-mono">
                {selectedPath.source.name} → {selectedPath.destination.name}
              </strong>
              <span className="netobs-pill">
                {formatTransport(selectedPath.transport, zh)}
              </span>
            </div>
            <dl className="netobs-readout-metrics netobs-mono">
              <div>
                <dt>{zh ? "上行 / 下行" : "Up / Down"}</dt>
                <dd>
                  {state.overlays.business
                    ? formatDirectionalRate(selectedPath.business)
                    : "—"}
                </dd>
              </div>
              <div>
                <dt>RTT P95</dt>
                <dd>
                  {state.overlays.diagnostic
                    ? formatRttMs(selectedPath.probe?.rttP95Ms)
                    : "—"}
                </dd>
              </div>
              <div>
                <dt>{zh ? "应答缺失" : "Timeout Rate"}</dt>
                <dd>
                  {state.overlays.diagnostic
                    ? formatTimeoutRate(selectedPath.probe, true)
                    : "—"}
                </dd>
              </div>
            </dl>
          </div>
        )}
      </section>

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
                void controller.setTableQuery({ state: event.target.value });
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
                <th scope="col">{zh ? "诊断探测" : "Diagnostic"}</th>
                <th scope="col">{zh ? "业务采集" : "Business"}</th>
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
                    onClick={() => handleSort("timeoutRate")}
                  >
                    <span>{zh ? "应答缺失" : "Timeout Rate"}</span>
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
                        <strong className="netobs-mono">
                          {item.source.name} → {item.destination.name}
                        </strong>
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
                    <td>
                      {state.overlays.diagnostic ? (
                        <div className="netobs-source-cell">
                          <span
                            className={`netobs-chip netobs-chip-${probeBadge.tone}`}
                          >
                            {item.probeConfigured
                              ? probeBadge.label
                              : zh
                                ? "未配置"
                                : "Off"}
                          </span>
                          <small className="netobs-mono">
                            {formatAge(
                              item.probe?.lastUpdatedAt,
                              overview?.serverTime,
                              lang,
                            )}
                          </small>
                        </div>
                      ) : (
                        <span className="netobs-text-muted">—</span>
                      )}
                    </td>
                    <td>
                      {state.overlays.business ? (
                        <div className="netobs-source-cell">
                          <span
                            className={`netobs-chip netobs-chip-${businessBadge.tone}`}
                          >
                            {item.businessExpected
                              ? businessBadge.label
                              : zh
                                ? "仅诊断"
                                : "Probe only"}
                          </span>
                          <small className="netobs-mono">
                            {formatAge(
                              item.business?.lastUpdatedAt,
                              overview?.serverTime,
                              lang,
                            )}
                          </small>
                        </div>
                      ) : (
                        <span className="netobs-text-muted">—</span>
                      )}
                    </td>
                    <td className="netobs-mono">
                      {state.overlays.business
                        ? formatDirectionalRate(item.business)
                        : "—"}
                    </td>
                    <td className="netobs-mono">
                      {state.overlays.diagnostic
                        ? formatTimeoutRate(item.probe)
                        : "—"}
                    </td>
                    <td className="netobs-mono">
                      {state.overlays.diagnostic
                        ? formatRttMs(item.probe?.rttP95Ms)
                        : "—"}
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

      <section className="netobs-panel" aria-labelledby="netobs-detail-heading">
        <div className="netobs-panel-head">
          <div>
            <h2 id="netobs-detail-heading">
              {selectedPath
                ? `${selectedPath.source.name} → ${selectedPath.destination.name}`
                : zh
                  ? "选择一条路径查看详情与趋势"
                  : "Select a path for details & trends"}
            </h2>
            {selectedPath && (
              <p className="netobs-detail-meta">
                {formatTransport(selectedPath.transport, zh)} ·{" "}
                {zh ? "源节点" : "Source"}:{" "}
                {formatOnline(selectedPath.health.sourceOnline, zh)} ·{" "}
                {zh ? "目的节点" : "Destination"}:{" "}
                {formatOnline(selectedPath.health.destinationOnline, zh)}
                {selectedPath.health.reason
                  ? ` · ${selectedPath.health.reason}`
                  : ""}
              </p>
            )}
          </div>
          <div className="netobs-table-filters">
            <select
              aria-label={zh ? "趋势指标" : "Trend metric"}
              value={trendMetric}
              onChange={(event) =>
                setTrendMetric(event.target.value as NetworkTrendMetric)
              }
            >
              <option value="rtt">RTT P95</option>
              <option value="loss">{zh ? "应答缺失率" : "Timeout Rate"}</option>
              <option value="up">{zh ? "业务上行" : "Business Up"}</option>
              <option value="down">{zh ? "业务下行" : "Business Down"}</option>
            </select>
            <select
              aria-label={zh ? "趋势时间范围" : "Trend range"}
              value={String(state.rangeSeconds)}
              onChange={(event) =>
                void controller.setRangeSeconds(
                  Number(event.target.value) as NetworkSampleRangeSeconds,
                )
              }
            >
              <option value="300">{zh ? "近 5 分钟" : "Last 5 min"}</option>
              <option value="900">{zh ? "近 15 分钟" : "Last 15 min"}</option>
            </select>
          </div>
        </div>

        {selectedPath && (
          <div className="netobs-detail-grid">
            <div
              className={`netobs-source-card ${!state.overlays.diagnostic ? "netobs-tile-muted" : ""}`}
            >
              <div className="netobs-source-head">
                <h3>{zh ? "诊断探测（独立数据源）" : "Diagnostic Probe"}</h3>
                <span
                  className={`netobs-chip netobs-chip-${describeSourceState(selectedPath.probe?.state, lang).tone}`}
                >
                  {selectedPath.probeConfigured
                    ? describeSourceState(selectedPath.probe?.state, lang).label
                    : zh
                      ? "未配置"
                      : "Unconfigured"}
                </span>
              </div>
              <div className="netobs-kv-list">
                <div className="netobs-kv">
                  <span>{zh ? "探测状态" : "Probe State"}</span>
                  <b className="netobs-mono">
                    {selectedPath.health.probeState}
                  </b>
                </div>
                <div className="netobs-kv">
                  <span>RTT P50 / P95</span>
                  <b className="netobs-mono">
                    {formatRttMs(selectedPath.probe?.rttP50Ms)} /{" "}
                    {formatRttMs(selectedPath.probe?.rttP95Ms)}
                  </b>
                </div>
                <div className="netobs-kv">
                  <span>{zh ? "应答缺失" : "Timeout Rate"}</span>
                  <b className="netobs-mono">
                    {formatTimeoutRate(selectedPath.probe, true)}
                  </b>
                </div>
                <div className="netobs-kv">
                  <span>{zh ? "采集窗口" : "Window"}</span>
                  <b className="netobs-mono">
                    {formatWindowRange(selectedPath.probe)}
                  </b>
                </div>
                <div className="netobs-kv">
                  <span>{zh ? "最近更新" : "Last Updated"}</span>
                  <b className="netobs-mono">
                    {formatUtcClock(selectedPath.probe?.lastUpdatedAt)} (
                    {formatAge(
                      selectedPath.probe?.lastUpdatedAt,
                      overview?.serverTime,
                      lang,
                    )}
                    )
                  </b>
                </div>
              </div>
            </div>

            <div
              className={`netobs-source-card ${!state.overlays.business ? "netobs-tile-muted" : ""}`}
            >
              <div className="netobs-source-head">
                <h3>{zh ? "业务采集（独立数据源）" : "Business Forwarding"}</h3>
                <span
                  className={`netobs-chip netobs-chip-${describeSourceState(selectedPath.business?.state, lang).tone}`}
                >
                  {selectedPath.businessExpected
                    ? describeSourceState(selectedPath.business?.state, lang)
                        .label
                    : zh
                      ? "仅诊断"
                      : "Probe only"}
                </span>
              </div>
              <div className="netobs-kv-list">
                <div className="netobs-kv">
                  <span>{zh ? "上行 / 下行" : "Up / Down"}</span>
                  <b className="netobs-mono">
                    {formatDirectionalRate(selectedPath.business)}
                  </b>
                </div>
                <div className="netobs-kv">
                  <span>{zh ? "采集窗口" : "Window"}</span>
                  <b className="netobs-mono">
                    {formatWindowRange(selectedPath.business)}
                  </b>
                </div>
                <div className="netobs-kv">
                  <span>{zh ? "最近更新" : "Last Updated"}</span>
                  <b className="netobs-mono">
                    {formatUtcClock(selectedPath.business?.lastUpdatedAt)} (
                    {formatAge(
                      selectedPath.business?.lastUpdatedAt,
                      overview?.serverTime,
                      lang,
                    )}
                    )
                  </b>
                </div>
                <div className="netobs-kv">
                  <span>{zh ? "统计口径" : "Scope"}</span>
                  <b>
                    {zh
                      ? "仅统计完整窗口内源侧转发应用字节，不含探针与控制流量"
                      : "Source-forwarded application bytes over complete windows only"}
                  </b>
                </div>
              </div>
            </div>
          </div>
        )}

        <div className="netobs-trend-wrap">
          {!selectedPath ? (
            <div className="netobs-empty-state">
              {zh
                ? "在上方拓扑或路径表中选择一条路径"
                : "Select a path above to inspect its trend"}
            </div>
          ) : !trendSeries.hasValues ? (
            <div className="netobs-empty-state">
              {zh
                ? "当前时间窗口内暂无可用样本点（缺失窗口已保留空点）"
                : "No valid sample points in this time window (missing windows preserved as gaps)"}
            </div>
          ) : (
            <svg
              className="netobs-trend-svg"
              viewBox={`0 0 ${TREND_WIDTH} ${TREND_HEIGHT}`}
              role="img"
              aria-label={
                zh
                  ? `${selectedPath.source.name} 到 ${selectedPath.destination.name} 趋势图`
                  : `Trend chart for ${selectedPath.source.name} to ${selectedPath.destination.name}`
              }
            >
              {[0, 1, 2, 3].map((index) => {
                const coordY = trendY0 + ((trendY1 - trendY0) * index) / 3;
                const tickValue =
                  trendSeries.maxValue != null
                    ? trendSeries.maxValue * (1 - index / 3)
                    : 0;
                return (
                  <g key={index}>
                    <line
                      x1={trendX0}
                      x2={trendX1}
                      y1={coordY}
                      y2={coordY}
                      className="netobs-trend-grid"
                    />
                    <text
                      x={trendX0 - 8}
                      y={coordY + 3}
                      textAnchor="end"
                      className="netobs-trend-label"
                    >
                      {tickValue.toFixed(tickValue >= 10 ? 0 : 1)}
                      {trendUnit}
                    </text>
                  </g>
                );
              })}

              {trendSegments.map((segment, index) => (
                <path
                  key={index}
                  d={segment.path}
                  className={`netobs-trend-line ${segment.stale ? "stale" : ""}`}
                />
              ))}

              {trendSeries.points.length > 0 && (
                <>
                  <text
                    x={trendX0}
                    y={TREND_HEIGHT - 8}
                    className="netobs-trend-label"
                  >
                    {formatUtcClock(trendSeries.points[0].windowStart)}
                  </text>
                  <text
                    x={trendX1}
                    y={TREND_HEIGHT - 8}
                    textAnchor="end"
                    className="netobs-trend-label"
                  >
                    {formatUtcClock(
                      trendSeries.points[trendSeries.points.length - 1]
                        .windowEnd,
                    )}
                  </text>
                </>
              )}
            </svg>
          )}
        </div>
      </section>
    </div>
  );
}

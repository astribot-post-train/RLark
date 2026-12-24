import type { ReactNode } from "react";
import {
  Activity,
  AlertTriangle,
  Eye,
  EyeOff,
  Pause,
  Play,
  RefreshCw,
  RotateCcw,
  Search,
} from "lucide-react";
import type {
  NetworkNodeRef,
  NetworkProbeState,
  NetworkTransport,
} from "./api";
import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";
import { formatUtcClock, type NetworkTone, type OverlayLayerName, type OverlayLayers } from "../lib/networkObservability";
import type { NetworkObservabilityError, NetworkObservabilityState, NetworkTableQuery } from "../lib/networkController.js";
import type { NetworkObservabilityScope } from "./scope";
import { recordedTransportLabel } from "../pages/network-observability/model";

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

type Translate = ReturnType<typeof bilingual>;

function NodeOptions({ nodes }: { nodes: NetworkNodeRef[] }) {
  return nodes.map((node) => (
    <option key={node.uid} value={node.uid}>
      {node.name} ({node.clusterId})
    </option>
  ));
}

function pollingStatus(
  { error, paused, hidden, refreshing }: NetworkObservabilityState,
  t: Translate,
): { tone: NetworkTone; text: string } {
  const tone = error ? "bad" : paused || hidden ? "muted" : "good";
  if (hidden) return { tone, text: t("页面隐藏 · 轮询已暂停", "Tab hidden · Polling paused") };
  if (paused) return { tone, text: t("已暂停自动刷新", "Auto-refresh paused") };
  if (refreshing) return { tone, text: t("正在刷新快照…", "Refreshing snapshot…") };
  return { tone, text: t("实时数据 · 每 5 秒串行刷新", "Live · 5s serial refresh") };
}

function ErrorBanner({ error, keepsSnapshot, t, onRetry }: {
  error: NetworkObservabilityError;
  keepsSnapshot: boolean;
  t: Translate;
  onRetry: () => void;
}) {
  const titles = {
    unavailable: t("观测依赖暂时不可用 (HTTP 503)", "Telemetry dependency unavailable (HTTP 503)"),
    stale_snapshot: t("快照已过期 (HTTP 409)", "Snapshot expired (HTTP 409)"),
    error: t("网络观测数据拉取失败", "Failed to load network observability data"),
  };
  return (
    <div className="netobs-error-banner" role="alert">
      <div className="netobs-error-main">
        <AlertTriangle size={16} />
        <div>
          <strong>{titles[error.kind]}</strong>
          <p>
            {error.message}
            {keepsSnapshot && t(" · 当前保留最后一次有效快照。", " · Retaining last good snapshot.")}
          </p>
        </div>
      </div>
      <button type="button" className="netobs-btn netobs-btn-primary" onClick={onRetry}>
        <RotateCcw size={14} />
        <span>{t("重试", "Retry")}</span>
      </button>
    </div>
  );
}

// The title, whether polling is live, paused or failing, the snapshot it shows, and the error banner.
export function PageHeader({ state, lang, onPause, onRefresh }: {
  state: NetworkObservabilityState;
  lang: Lang;
  onPause: () => void;
  onRefresh: () => void;
}) {
  const t = bilingual(lang === "zh");
  const { overview, error, paused, staleRefresh } = state;
  const status = pollingStatus(state, t);
  return (
    <>
      <header className="netobs-head">
        <div className="netobs-title-group">
          <div className="netobs-eyebrow">
            <Activity size={14} />
            <span>{t("集群管理 · 实时观测", "Clusters · Live Telemetry")}</span>
          </div>
          <h1>{t("网络观测", "Network Observability")}</h1>
        </div>
        <div className="netobs-status-bar">
          <span className={`netobs-dot netobs-dot-${status.tone}`} />
          <span className="netobs-status-text">{status.text}</span>
          {overview?.snapshotId && (
            <span className="netobs-pill netobs-mono" title={overview.snapshotId}>
              {t("快照", "Snapshot")} {formatUtcClock(overview.serverTime)}
            </span>
          )}
          {staleRefresh.count > 0 && (
            <span className="netobs-pill netobs-pill-warn">
              {`${t("已自动刷新过期快照", "Stale snapshot refreshed")} (${staleRefresh.count})`}
            </span>
          )}
          <button type="button" className="netobs-btn" onClick={onPause}>
            {paused ? <Play size={14} /> : <Pause size={14} />}
            <span>{paused ? t("恢复", "Resume") : t("暂停", "Pause")}</span>
          </button>
          <button type="button" className="netobs-btn" onClick={onRefresh} disabled={state.loading}>
            <RefreshCw size={14} className={state.refreshing ? "netobs-spin" : ""} />
            <span>{t("立即刷新", "Refresh")}</span>
          </button>
        </div>
      </header>
      {error && <ErrorBanner error={error} keepsSnapshot={Boolean(overview)} t={t} onRetry={onRefresh} />}
    </>
  );
}

function OverlayToggles({ shown, t, onOverlay }: {
  shown: OverlayLayers;
  t: Translate;
  onOverlay: (layer: OverlayLayerName) => void;
}) {
  const layers = [
    ["diagnostic", t("诊断覆盖层", "Diagnostic Overlay")],
    ["business", t("业务覆盖层", "Business Overlay")],
  ] as const;
  return (
    <div className="netobs-overlay-controls" role="group" aria-label={t("独立数据覆盖层", "Independent data overlays")}>
      {layers.map(([layer, label]) => (
        <button
          key={layer}
          type="button"
          className={`netobs-toggle ${shown[layer] ? "active" : ""}`}
          aria-pressed={shown[layer]}
          onClick={() => onOverlay(layer)}
        >
          {shown[layer] ? <Eye size={14} /> : <EyeOff size={14} />}
          <span>{label}</span>
        </button>
      ))}
    </div>
  );
}

// The cluster and node the page looks at, the two data overlays, and a caption naming the scope.
export function ScopeBar({ state, lang, clusters, nodes, clusterName, nodeName, backToGlobal, onScope, onOverlay }: {
  state: NetworkObservabilityState;
  lang: Lang;
  clusters: { id: string; name?: string }[];
  nodes: NetworkNodeRef[];
  clusterName: string;
  nodeName: string;
  backToGlobal: ReactNode;
  onScope: (scope: NetworkObservabilityScope) => void;
  onOverlay: (layer: OverlayLayerName) => void;
}) {
  const t = bilingual(lang === "zh");
  // The overview lists the nodes of every cluster, whatever the scope.
  const { cluster } = state.scope;
  const scopeNodes = cluster ? nodes.filter((node) => node.clusterId === cluster) : nodes;
  const scopeParts = [clusterName && `${t("集群", "Cluster")} ${clusterName}`, nodeName && `${t("节点", "Node")} ${nodeName}`]
    .filter(Boolean);
  return (
    <>
      <section className="netobs-scope-bar" aria-label={t("观测范围与覆盖层", "Scope and overlays")}>
        <div className="netobs-scope-controls">
          <label className="netobs-field">
            <span>{t("集群范围", "Cluster")}</span>
            <select
              aria-label={t("集群范围", "Cluster scope")}
              value={cluster}
              onChange={(event) => onScope({ cluster: event.target.value, node: "" })}
            >
              <option value="">{t("全部集群", "All clusters")}</option>
              {clusters.map(({ id, name }) => <option key={id} value={id}>{name || id}</option>)}
            </select>
          </label>
          <label className="netobs-field">
            <span>{t("节点范围", "Node")}</span>
            <select
              aria-label={t("节点范围", "Node scope")}
              value={state.scope.node}
              disabled={scopeNodes.length === 0}
              onChange={(event) => onScope({ cluster, node: event.target.value })}
            >
              <option value="">{t("全部节点", "All nodes")}</option>
              <NodeOptions nodes={scopeNodes} />
            </select>
          </label>
          {backToGlobal}
        </div>
        <OverlayToggles shown={state.overlays} t={t} onOverlay={onOverlay} />
      </section>
      <p className="netobs-scope-caption">
        {t("当前范围：", "Scope: ")}
        {scopeParts.length ? scopeParts.join(" + ") : t("全部集群", "All clusters")}
        {t(" · 摘要与路径表共用同一快照", " · Shared across summary and path table")}
      </p>
    </>
  );
}

// The path table's text search and its server-side filters; a filter change starts over from the first page.
export function PathFilters({ tableQuery, nodes, lang, searchText, onSearch, onQuery }: {
  tableQuery: NetworkTableQuery;
  nodes: NetworkNodeRef[];
  lang: Lang;
  searchText: string;
  onSearch: (text: string) => void;
  onQuery: (patch: Partial<NetworkTableQuery>) => void;
}) {
  const zh = lang === "zh";
  const t = bilingual(zh);
  return (
    <div className="netobs-table-filters">
      <div className="netobs-search-box">
        <Search size={14} />
        <input
          type="search"
          value={searchText}
          onChange={(event) => onSearch(event.target.value)}
          placeholder={t("过滤节点名 / UID / 集群", "Filter node / UID / cluster")}
          aria-label={t("过滤路径", "Filter paths")}
        />
      </div>
      <select
        aria-label={t("链路类型", "Transport")}
        value={tableQuery.transport}
        onChange={(event) => onQuery({ transport: event.target.value as NetworkTransport | "" })}
      >
        <option value="">{t("全部链路", "All transports")}</option>
        {(["ssh_relay", "direct_tcp"] as const).map((transport) => (
          <option key={transport} value={transport}>{recordedTransportLabel(transport, zh)}</option>
        ))}
      </select>
      <select
        aria-label={t("探测状态", "Probe state")}
        value={tableQuery.state}
        onChange={(event) => onQuery({ state: event.target.value as NetworkProbeState | "" })}
      >
        {PROBE_STATE_OPTIONS.map((option) => <option key={option.value} value={option.value}>{t(option.zh, option.en)}</option>)}
      </select>
      <select aria-label={t("源节点", "Source node")} value={tableQuery.source} onChange={(event) => onQuery({ source: event.target.value })}>
        <option value="">{t("全部源节点", "All sources")}</option>
        <NodeOptions nodes={nodes} />
      </select>
      <select
        aria-label={t("目的节点", "Destination node")}
        value={tableQuery.destination}
        onChange={(event) => onQuery({ destination: event.target.value })}
      >
        <option value="">{t("全部目的节点", "All destinations")}</option>
        <NodeOptions nodes={nodes} />
      </select>
    </div>
  );
}

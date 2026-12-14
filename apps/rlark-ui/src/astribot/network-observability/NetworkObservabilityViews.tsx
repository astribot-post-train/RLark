import type { ReactNode } from "react";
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
import type {
  NetworkNodeRef,
  NetworkPathSummary,
  NetworkPathsSort,
  NetworkProbeState,
  NetworkTransport,
} from "../../api";
import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";
import {classifyPathStatus, describeSourceState, formatAge, formatDirectionalRate, formatNoReplyRate, formatRateMbps, formatRttMs, formatUtcClock, type NetworkTone} from "../lib/networkObservability";
import {type NetworkTableQuery} from "../lib/networkController.js";
import {type NetworkObservabilityState} from "../lib/networkController.js";
import type { NetworkObservabilityScope } from "../../utils/route";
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

const SORTABLE_COLUMNS: Record<string, [NetworkPathsSort, string, string]> = {
  state: ["state", "状态", "State"],
  rate: ["upBps", "上行 / 下行", "Up / Down"],
  noReply: ["noReplyRate", "无应答率", "No Reply Rate"],
  rtt: ["rttP95Ms", "RTT P95", "RTT P95"],
  updated: ["updatedAt", "更新时间", "Updated"],
};

function NodeOptions({ nodes }: { nodes: NetworkNodeRef[] }) {
  return nodes.map((node) => (
    <option key={node.uid} value={node.uid}>
      {node.name} ({node.clusterId})
    </option>
  ));
}

// The title, whether polling is live, paused or failing, the snapshot it shows, and the error banner.
export function PageHeader({ state, lang, onPause, onRefresh }: {
  state: NetworkObservabilityState;
  lang: Lang;
  onPause: () => void;
  onRefresh: () => void;
}) {
  const t = bilingual(lang === "zh");
  const overview = state.overview;
  const statusDotTone: NetworkTone = state.error ? "bad" : state.paused || state.hidden ? "muted" : "good";
  const liveStatusText = state.hidden
    ? t("页面隐藏 · 轮询已暂停", "Tab hidden · Polling paused")
    : state.paused
      ? t("已暂停自动刷新", "Auto-refresh paused")
      : state.refreshing
        ? t("正在刷新快照…", "Refreshing snapshot…")
        : t("实时数据 · 每 5 秒串行刷新", "Live · 5s serial refresh");
  const errorTitle = {
    unavailable: t("观测依赖暂时不可用 (HTTP 503)", "Telemetry dependency unavailable (HTTP 503)"),
    stale_snapshot: t("快照已过期 (HTTP 409)", "Snapshot expired (HTTP 409)"),
    error: t("网络观测数据拉取失败", "Failed to load network observability data"),
  };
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
          <span className={`netobs-dot netobs-dot-${statusDotTone}`} />
          <span className="netobs-status-text">{liveStatusText}</span>
          {overview?.snapshotId && (
            <span className="netobs-pill netobs-mono" title={overview.snapshotId}>
              {t("快照", "Snapshot")} {formatUtcClock(overview.serverTime)}
            </span>
          )}
          {state.staleRefresh.count > 0 && (
            <span className="netobs-pill netobs-pill-warn">
              {`${t("已自动刷新过期快照", "Stale snapshot refreshed")} (${state.staleRefresh.count})`}
            </span>
          )}
          <button type="button" className="netobs-btn" onClick={onPause}>
            {state.paused ? <Play size={14} /> : <Pause size={14} />}
            <span>{state.paused ? t("恢复", "Resume") : t("暂停", "Pause")}</span>
          </button>
          <button type="button" className="netobs-btn" onClick={onRefresh} disabled={state.loading}>
            <RefreshCw size={14} className={state.refreshing ? "netobs-spin" : ""} />
            <span>{t("立即刷新", "Refresh")}</span>
          </button>
        </div>
      </header>
      {state.error && (
        <div className="netobs-error-banner" role="alert">
          <div className="netobs-error-main">
            <AlertTriangle size={16} />
            <div>
              <strong>{errorTitle[state.error.kind]}</strong>
              <p>
                {state.error.message}
                {overview && t(" · 当前保留最后一次有效快照。", " · Retaining last good snapshot.")}
              </p>
            </div>
          </div>
          <button type="button" className="netobs-btn netobs-btn-primary" onClick={onRefresh}>
            <RotateCcw size={14} />
            <span>{t("重试", "Retry")}</span>
          </button>
        </div>
      )}
    </>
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
  onOverlay: (layer: "diagnostic" | "business") => void;
}) {
  const t = bilingual(lang === "zh");
  const scopeParts = [clusterName && `${t("集群", "Cluster")} ${clusterName}`, nodeName && `${t("节点", "Node")} ${nodeName}`]
    .filter(Boolean);
  const overlays = [["diagnostic", t("诊断覆盖层", "Diagnostic Overlay")], ["business", t("业务覆盖层", "Business Overlay")]] as const;
  return (
    <>
      <section className="netobs-scope-bar" aria-label={t("观测范围与覆盖层", "Scope and overlays")}>
        <div className="netobs-scope-controls">
          <label className="netobs-field">
            <span>{t("集群范围", "Cluster")}</span>
            <select
              aria-label={t("集群范围", "Cluster scope")}
              value={state.scope.cluster}
              onChange={(event) => onScope({ cluster: event.target.value, node: state.scope.node })}
            >
              <option value="">{t("全部集群", "All clusters")}</option>
              {clusters.map((cluster) => <option key={cluster.id} value={cluster.id}>{cluster.name || cluster.id}</option>)}
            </select>
          </label>
          <label className="netobs-field">
            <span>{t("节点范围", "Node")}</span>
            <select
              aria-label={t("节点范围", "Node scope")}
              value={state.scope.node}
              disabled={nodes.length === 0}
              onChange={(event) => onScope({ cluster: state.scope.cluster, node: event.target.value })}
            >
              <option value="">{t("全部节点", "All nodes")}</option>
              <NodeOptions nodes={nodes} />
            </select>
          </label>
          {backToGlobal}
        </div>
        <div className="netobs-overlay-controls" role="group" aria-label={t("独立数据覆盖层", "Independent data overlays")}>
          {overlays.map(([layer, label]) => (
            <button
              key={layer}
              type="button"
              className={`netobs-toggle ${state.overlays[layer] ? "active" : ""}`}
              aria-pressed={state.overlays[layer]}
              onClick={() => onOverlay(layer)}
            >
              {state.overlays[layer] ? <Eye size={14} /> : <EyeOff size={14} />}
              <span>{label}</span>
            </button>
          ))}
        </div>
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

export function KpiTiles({ state, lang, clusterCount, onLocateAnomaly }: {
  state: NetworkObservabilityState;
  lang: Lang;
  clusterCount: number;
  onLocateAnomaly: () => void;
}) {
  const t = bilingual(lang === "zh");
  const coverage = state.overview?.coverage ?? null;
  const { diagnostic, business } = state.overlays;
  const businessHidden = t("业务覆盖层已隐藏", "Business overlay hidden");
  const muted = (shown: boolean) => `netobs-tile ${shown ? "" : "netobs-tile-muted"}`;
  return (
    <section className="netobs-kpis" aria-label={t("观测摘要", "Observability Summary")}>
      <div className="netobs-tile">
        <span className="netobs-tile-label">{t("登记节点", "Registered Nodes")}</span>
        <strong className="netobs-mono">{coverage ? coverage.registeredNodes : "—"}</strong>
        <small>
          {state.scope.cluster ? t("当前所选集群", "Selected cluster") : t(`${clusterCount} 个集群`, `${clusterCount} clusters`)}
        </small>
      </div>

      <div className={muted(diagnostic)}>
        <span className="netobs-tile-label">{t("探测覆盖", "Probe Coverage")}</span>
        <strong className="netobs-mono">{coverage ? `${coverage.freshProbes} / ${coverage.configuredProbes}` : "—"}</strong>
        <small>
          {!diagnostic
            ? t("诊断覆盖层已隐藏", "Diagnostic overlay hidden")
            : coverage?.probeUpdatedAt
              ? `${t("新鲜 / 已配置 · 更新", "Fresh / configured ·")} ${formatUtcClock(coverage.probeUpdatedAt)}`
              : t("暂无新鲜探测", "No fresh probe yet")}
        </small>
      </div>

      <div className={muted(business)}>
        <span className="netobs-tile-label">{t("业务采集覆盖", "Business Coverage")}</span>
        <strong className="netobs-mono">
          {coverage ? `${coverage.freshBusinessPaths} / ${coverage.expectedBusinessPaths}` : "—"}
        </strong>
        <small>{t("业务覆盖仅包含已配置路径", "Business coverage includes only configured paths")}</small>
        <small>
          {!business
            ? businessHidden
            : coverage?.businessUpdatedAt
              ? `${t("有效新鲜 / 预期 · 更新", "Fresh valid / expected ·")} ${formatUtcClock(coverage.businessUpdatedAt)}`
              : t("暂无有效业务读数", "No fresh business reading")}
        </small>
      </div>

      <button
        type="button"
        className="netobs-tile netobs-tile-button"
        disabled={!coverage || coverage.anomalies === 0}
        onClick={onLocateAnomaly}
      >
        <span className="netobs-tile-label">{t("异常路径", "Anomalous Paths")}</span>
        <strong className={`netobs-mono ${coverage && coverage.anomalies > 0 ? "netobs-text-warn" : ""}`}>
          {coverage ? coverage.anomalies : "—"}
        </strong>
        <small>{t("新鲜探测降级、超时或不可达 · 点击定位", "Fresh degraded, timeout or unreachable · Click to locate")}</small>
      </button>

      <div className={muted(business)}>
        <span className="netobs-tile-label">{t("业务转发速率", "Business Forwarding Rate")}</span>
        <strong className="netobs-mono">{business && coverage ? `${formatRateMbps(coverage.businessRateBps)} Mbps` : "—"}</strong>
        <small>
          {!business
            ? businessHidden
            : coverage && coverage.freshBusinessPaths > 0
              ? t(
                  `${coverage.freshBusinessPaths} 条有效路径 · 完整窗口之和`,
                  `${coverage.freshBusinessPaths} valid paths · complete window sum`,
                )
              : t("暂无有效业务窗口", "No valid business window")}
        </small>
      </div>
    </section>
  );
}

export function PathTable({ items, state, lang, clusterNameById, onSort, onSelect }: {
  items: NetworkPathSummary[];
  state: NetworkObservabilityState;
  lang: Lang;
  clusterNameById: Map<string, string>;
  onSort: (column: NetworkPathsSort) => void;
  onSelect: (pathId: string) => void;
}) {
  const zh = lang === "zh";
  const t = bilingual(zh);
  const clusterName = (id: string) => clusterNameById.get(id) ?? id;
  const sortHeader = (key: keyof typeof SORTABLE_COLUMNS) => {
    const [column, zhLabel, enLabel] = SORTABLE_COLUMNS[key];
    return (
      <th scope="col">
        <button type="button" className="netobs-sort-btn" onClick={() => onSort(column)}>
          <span>{t(zhLabel, enLabel)}</span>
          <ArrowUpDown size={12} />
        </button>
      </th>
    );
  };
  const { diagnostic, business } = state.overlays;
  return (
    <div className="netobs-table-scroll">
      <table className="netobs-table">
        <thead>
          <tr>
            <th scope="col">{t("源 → 目的", "Source → Destination")}</th>
            <th scope="col">{t("链路", "Transport")}</th>
            {sortHeader("state")}
            <th scope="col" title={t("诊断新鲜度", "Diagnostic freshness")}>{t("探测", "Probe")}</th>
            <th scope="col" title={t("业务新鲜度", "Business freshness")}>{t("业务", "Business")}</th>
            {sortHeader("rate")}
            {sortHeader("noReply")}
            {sortHeader("rtt")}
            <th scope="col" className="netobs-mono">{t("建连 P95", "Connect P95")}</th>
            {sortHeader("updated")}
          </tr>
        </thead>
        <tbody>
          {items.map((item) => {
            const status = classifyPathStatus(item, lang);
            const isSelected = item.pathId === state.selectedPathId;
            const sources = [
              { key: "diagnostic", enabled: item.probeConfigured, sample: item.probe, label: t("诊断", "Diagnostic") },
              { key: "business", enabled: item.businessExpected, sample: item.business, label: t("业务", "Business") },
            ] as const;
            return (
              <tr key={item.pathId} className={isSelected ? "selected" : ""} onClick={() => onSelect(item.pathId)}>
                <td>
                  <div className="netobs-path-cell">
                    <button type="button" className="netobs-path-button netobs-mono" aria-pressed={isSelected}>
                      {item.source.name} → {item.destination.name}
                    </button>
                    <small>{clusterName(item.source.clusterId)} → {clusterName(item.destination.clusterId)}</small>
                  </div>
                </td>
                <td><span className="netobs-pill">{recordedTransportLabel(item.transport, zh)}</span></td>
                <td><span className={`netobs-chip netobs-chip-${status.tone}`} title={status.hint}>{status.label}</span></td>
                {sources.map(({ key, enabled, sample, label }) => {
                  const shown = state.overlays[key] && enabled;
                  const badge = describeSourceState(sample?.state, lang);
                  const freshness = !state.overlays[key]
                    ? t("已隐藏", "Overlay hidden")
                    : !enabled
                      ? t("未配置", "Unconfigured")
                      : `${badge.label} · ${formatAge(sample?.lastUpdatedAt, state.overview?.serverTime, lang)}`;
                  return (
                    <td key={key}>
                      <span
                        className={`netobs-dot netobs-dot-${shown ? badge.tone : "muted"}`}
                        role="img"
                        title={`${label} · ${freshness}`}
                        aria-label={`${label} · ${freshness}`}
                        data-freshness={shown ? (sample?.state ?? "missing") : undefined}
                      />
                    </td>
                  );
                })}
                <td className="netobs-mono">{business ? formatDirectionalRate(item.business) : "—"}</td>
                <td className="netobs-mono">{diagnostic ? formatNoReplyRate(item.probe) : "—"}</td>
                <td className="netobs-mono">{diagnostic ? formatRttMs(item.probe?.rttP95Ms) : "—"}</td>
                <td className="netobs-mono">{formatRttMs(item.probe?.connectP95Ms)}</td>
                <td className="netobs-mono">{formatUtcClock(item.probe?.lastUpdatedAt ?? item.business?.lastUpdatedAt)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

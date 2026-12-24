import type { ReactNode } from "react";
import { Eye, EyeOff, Search } from "lucide-react";
import type { NetworkClusterRef, NetworkNodeRef, NetworkProbeState, NetworkTransport } from "./api";
import type { Lang } from "../../i18n";
import { bilingual, type ZhEn } from "../i18n";
import type { OverlayLayerName, OverlayLayers } from "../lib/networkObservability";
import type { NetworkObservabilityState, NetworkTableQuery } from "../lib/networkController.js";
import type { NetworkObservabilityScope } from "./scope";
import { recordedTransportLabel } from "../pages/network-observability/model";

const PROBE_STATE_OPTIONS: [NetworkProbeState | "", ZhEn][] = [
  ["", ["全部探测状态", "All probe states"]],
  ["unreachable", ["不可达", "Unreachable"]],
  ["timeout", ["超时", "Timeout"]],
  ["degraded", ["降级", "Degraded"]],
  ["healthy", ["正常", "Healthy"]],
  ["queued", ["排队中", "Queued"]],
  ["insufficient_samples", ["样本不足", "Low samples"]],
  ["unconfigured", ["未配置", "Unconfigured"]],
  ["unsupported", ["不支持", "Unsupported"]],
  ["unknown", ["未知", "Unknown"]],
];

type Translate = ReturnType<typeof bilingual>;

function NodeOptions({ nodes }: { nodes: NetworkNodeRef[] }) {
  return nodes.map((node) => (
    <option key={node.uid} value={node.uid}>
      {node.name} ({node.clusterId})
    </option>
  ));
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
  clusters: NetworkClusterRef[];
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
              {clusters.map(({ id, name }) => <option key={id} value={id}>{name}</option>)}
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
        {PROBE_STATE_OPTIONS.map(([value, label]) => <option key={value} value={value}>{t(...label)}</option>)}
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

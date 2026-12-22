import type { RefObject } from "react";
import { ArrowDown, ArrowRight, X } from "lucide-react";
import { stationLinkRates, type StationTelemetryPath } from "../../lib/stationTelemetry";
import { StationLinkHealth } from "./StationLinkCharts";
import type { StationNodeSelection } from "./StationMap";
import type { EdgeMetricSummary } from "./StationMapCanvas";
import {
  formatByteRate,
  probeFailedLabel,
  stationLinkStatuses,
  stationMapTone,
  type StationMapEdge,
  type StationMapVertex,
} from "./stationMap";

type ChartRow = EdgeMetricSummary & { edge: StationMapEdge };

type Props = {
  id: string;
  inspectorRef: RefObject<HTMLElement | null>;
  distributionID: string;
  siteNetworkID: string;
  zh: boolean;
  alerts: boolean;
  edges: StationMapEdge[];
  observedLinks: ChartRow[];
  hasAttention: boolean;
  selected?: StationMapEdge;
  selectedPath?: StationTelemetryPath;
  selectedSite?: StationMapVertex;
  openSite?: string;
  linkMetrics: Map<string, EdgeMetricSummary>;
  keyOf: (path: StationTelemetryPath) => string;
  siteLabel: (key: string) => string;
  edgeSites: (edge: StationMapEdge) => string[];
  edgeLabel: (edge: StationMapEdge) => string;
  rtt: (ms?: number) => string;
  onPathKey: (key: string) => void;
  onSelectEdge: (edgeID: string) => void;
  onClose: () => void;
  onExpandAll: () => void;
  onInspect: (target: StationNodeSelection) => void;
};

const listHeadLabels = {
  attention: ["待关注链路", "Links with issues"],
  all: ["站间链路", "Inter-site links"],
} as const;

const emptyLabels = {
  alerts: ["没有异常链路", "No links with issues"],
  all: ["暂无站间链路上报", "No inter-site link reports yet"],
} as const;

export function StationMapInspector({
  id,
  inspectorRef,
  distributionID,
  siteNetworkID,
  zh,
  alerts,
  edges,
  observedLinks,
  hasAttention,
  selected,
  selectedPath,
  selectedSite,
  openSite,
  linkMetrics,
  keyOf,
  siteLabel,
  edgeSites,
  edgeLabel,
  rtt,
  onPathKey,
  onSelectEdge,
  onClose,
  onExpandAll,
  onInspect,
}: Props) {
  const lang = zh ? 0 : 1;
  const noSample = zh ? "无样本" : "No sample";
  const loss = zh ? "未采集" : "Not measured";
  const outboundLabel = zh ? "出站" : "Outbound";
  const inboundLabel = zh ? "入站" : "Inbound";

  return (
    <aside
      ref={inspectorRef}
      tabIndex={-1}
      className="station-map-inspector"
      aria-label={zh ? "拓扑详情" : "Topology details"}
    >
      {selectedPath && selected ? (() => {
        const selectedRates = stationLinkRates(selectedPath);
        const pathTone = stationMapTone(selectedPath);
        const metrics = linkMetrics.get(selected.id)!;
        return (
          <section className="station-map-selected">
            <header className="station-rail-header">
              <h3>{zh ? "链路详情" : "Link details"}</h3>
              <button
                type="button"
                aria-label={zh ? "关闭链路详情" : "Close link details"}
                onClick={onClose}
              >
                <X size={15} aria-hidden="true" />
              </button>
            </header>
            <div className="station-rail-endpoints">
              {edgeSites(selected).map((name, index) => (
                <strong key={index}>{name}</strong>
              ))}
            </div>
            <div className="station-rail-directions" aria-label={zh ? "站间流量" : "Inter-site traffic"}>
              {([[outboundLabel, "outbound"], [inboundLabel, "inbound"]] as const).map(([label, direction]) => {
                const value = metrics[direction];
                return (
                  <div data-direction={direction} key={direction}>
                    <span>{label}</span>
                    <strong>{value === undefined ? noSample : formatByteRate(value, zh)}</strong>
                  </div>
                );
              })}
            </div>
            <label className="station-map-direction">
              {zh ? "节点上报方向" : "Reported node direction"}
              <select value={keyOf(selectedPath)} onChange={(event) => onPathKey(event.target.value)}>
                {selected.paths.map((path) => (
                  <option title={`${path.source} → ${path.destination}`} key={keyOf(path)} value={keyOf(path)}>
                    {path.sourceNode} → {path.destination.split("/").at(-1)}
                  </option>
                ))}
              </select>
            </label>
            <dl className="station-rail-readings">
              <div>
                <dt>HTTP RTT</dt>
                <dd>
                  {rtt(!selectedPath.stale && selectedPath.responseUs !== undefined ? selectedPath.responseUs / 1000 : undefined)}
                </dd>
              </div>
              <div>
                <dt>{zh ? "探测状态" : "Probe status"}</dt>
                <dd data-tone={pathTone}>
                  {pathTone === "down" ? probeFailedLabel[lang] : stationLinkStatuses[pathTone][lang]}
                </dd>
              </div>
              <div>
                <dt>{zh ? "上传速率" : "Upload rate"}</dt>
                <dd>{formatByteRate(selectedRates.upload, zh)}</dd>
              </div>
              <div>
                <dt>{zh ? "下载速率" : "Download rate"}</dt>
                <dd>{formatByteRate(selectedRates.download, zh)}</dd>
              </div>
              <div>
                <dt>{zh ? "丢包率" : "Packet loss"}</dt>
                <dd>{loss}</dd>
              </div>
              <div>
                <dt>{zh ? "上报时间" : "Reported"}</dt>
                <dd>{new Date(selectedPath.observedAt).toLocaleTimeString(zh ? "zh-CN" : "en")}</dd>
              </div>
            </dl>
            <button
              type="button"
              className="station-map-inspect-action"
              onClick={() => document.getElementById(distributionID)?.focus()}
            >
              {zh ? "查看节点流量分布" : "View traffic by node"}
              <ArrowDown size={14} />
            </button>
            <button
              type="button"
              className="station-map-inspect-action"
              onClick={() => onInspect({ source: selectedPath.source, target: selectedPath.destination })}
            >
              {zh ? "查看节点路径" : "Inspect node path"}
              <ArrowRight size={14} />
            </button>
          </section>
        );
      })() : selectedSite ? (
        <section className="station-map-selected">
          <header className="station-rail-header">
            <h3>{siteLabel(selectedSite.id)}</h3>
            <button type="button" aria-label={zh ? "收起站点网络" : "Collapse site network"} onClick={onClose}>
              <X size={15} aria-hidden="true" />
            </button>
          </header>
          <p>
            {zh
              ? `${selectedSite.members.length} 个已接入节点`
              : `${selectedSite.members.length} enrolled nodes`}
          </p>
          {openSite !== undefined && (
            <button
              type="button"
              className="station-map-inspect-action"
              onClick={() => document.getElementById(siteNetworkID)?.focus()}
            >
              {zh ? "查看站点网络" : "View site network"}
              <ArrowDown size={14} aria-hidden="true" />
            </button>
          )}
        </section>
      ) : (
        <>
          <StationLinkHealth links={edges} zh={zh} />
          {observedLinks.length ? (
            <section className="station-rail-links">
              <header className="station-rail-list-head">
                <h3>{listHeadLabels[hasAttention ? "attention" : "all"][lang]}</h3>
                <small>{zh ? "最高 RTT" : "Max RTT"}</small>
              </header>
              {observedLinks.map(({ edge, maxRttMs }) => (
                <button
                  key={edge.id}
                  type="button"
                  className="station-rail-link"
                  data-tone={edge.tone}
                  aria-label={edgeLabel(edge)}
                  onClick={() => onSelectEdge(edge.id)}
                >
                  <span className="station-rail-endpoints">
                    {edgeSites(edge).map((name, index) => (
                      <span key={index}>{name}</span>
                    ))}
                  </span>
                  <span className="station-rail-signal">
                    <strong>{rtt(maxRttMs)}</strong>
                    <small>{stationLinkStatuses[edge.tone][lang]}</small>
                  </span>
                </button>
              ))}
              {edges.length > observedLinks.length && (
                <button
                  type="button"
                  className="station-rail-all"
                  onClick={() => {
                    onExpandAll();
                    document.getElementById(`${id}-link-stats`)?.focus();
                  }}
                >
                  {zh ? `查看全部 ${edges.length} 条链路` : `View all ${edges.length} links`}
                  <ArrowDown size={14} />
                </button>
              )}
            </section>
          ) : (
            <div className="station-rail-empty">
              <p>{emptyLabels[alerts ? "alerts" : "all"][lang]}</p>
            </div>
          )}
        </>
      )}
    </aside>
  );
}

import type { RefObject } from "react";
import { Server } from "lucide-react";
import { stationLinkRates } from "../../lib/stationTelemetry";
import { fitLabel } from "./model";
import {
  formatByteRate,
  onActivateKey,
  stationCard,
  stationLinkLabel,
  stationLinkStatuses,
  stationLinkTrafficPending,
  type StationLinkHistory,
  type StationMapEdge,
  type StationMapVertex,
} from "./stationMap";

export type EdgeMetricSummary = {
  outbound?: number;
  inbound?: number;
  traffic?: number;
  maxRttMs?: number;
};

type Props = {
  id: string;
  canvasRef: RefObject<HTMLDivElement | null>;
  scene: { width: number; height: number; cards: StationMapVertex[] };
  edges: StationMapEdge[];
  linkMetrics: Map<string, EdgeMetricSummary>;
  history?: StationLinkHistory;
  now: number;
  paused: boolean;
  zh: boolean;
  renderScale: number;
  selectedEdgeID?: string;
  selectedSiteID?: string;
  siteLabel: (key: string) => string;
  edgeSites: (edge: StationMapEdge) => string[];
  edgeLabel: (edge: StationMapEdge) => string;
  rtt: (ms?: number) => string;
  onSelectEdge: (edgeID: string) => void;
  onSelectSite: (cardID: string) => void;
};

const samplingLabels = {
  paused: ["待采样", "Pending"],
  live: ["采样中", "Sampling"],
} as const;

export function StationMapCanvas({
  id,
  canvasRef,
  scene,
  edges,
  linkMetrics,
  history,
  now,
  paused,
  zh,
  renderScale,
  selectedEdgeID,
  selectedSiteID,
  siteLabel,
  edgeSites,
  edgeLabel,
  rtt,
  onSelectEdge,
  onSelectSite,
}: Props) {
  const lang = zh ? 0 : 1;
  const outboundLabel = zh ? "出站" : "Outbound";
  const inboundLabel = zh ? "入站" : "Inbound";
  const noSample = zh ? "无样本" : "No sample";
  const loss = zh ? "未采集" : "Not measured";
  const sampling = samplingLabels[paused ? "paused" : "live"][lang];

  return (
    <div
      className="station-map-canvas"
      ref={canvasRef}
      tabIndex={0}
      aria-label={zh ? "全局拓扑，可滚动" : "Global topology, scrollable"}
    >
      <svg
        style={{
          width: `${(scene.width * renderScale).toFixed(1)}px`,
          aspectRatio: `${scene.width} / ${scene.height}`,
        }}
        viewBox={`0 0 ${scene.width} ${scene.height}`}
        role="group"
        aria-label={zh ? "站点及站间链路" : "Sites and inter-site links"}
      >
        <defs>
          <pattern id={`${id}-grid`} width="20" height="20" patternUnits="userSpaceOnUse">
            <circle cx="1" cy="1" r=".8" className="station-map-dot" />
          </pattern>
        </defs>
        <rect width={scene.width} height={scene.height} fill={`url(#${id}-grid)`} />
        {edges.map((edge) => {
          const moving =
            !paused &&
            edge.paths.some((path) => {
              const { upload, download } = stationLinkRates(path);
              return (upload ?? 0) > 0 || (download ?? 0) > 0;
            });
          return (
            <g
              className="station-map-connection"
              data-tone={edge.tone}
              data-selected={edge.id === selectedEdgeID}
              data-moving={moving}
              key={edge.id}
            >
              <path className="station-map-wire" d={edge.d} />
              <path className="station-map-wire-motion" d={edge.d} />
              <path className="station-map-hit" d={edge.d} onClick={() => onSelectEdge(edge.id)} />
              {Math.hypot(edge.label.x - edge.anchor.x, edge.label.y - edge.anchor.y) > 11 && (
                <path
                  className="station-map-leader"
                  d={`M ${edge.anchor.x} ${edge.anchor.y} L ${edge.label.x} ${edge.label.y}`}
                />
              )}
            </g>
          );
        })}
        {edges.map((edge) => {
          const { outbound, inbound, traffic, maxRttMs } = linkMetrics.get(edge.id)!;
          const pendingTraffic =
            traffic === undefined && stationLinkTrafficPending(history?.get(edge.id), now);
          const rate = (value?: number) =>
            value !== undefined ? formatByteRate(value, zh) : pendingTraffic ? sampling : noSample;
          const rttText = maxRttMs === undefined ? noSample : rtt(maxRttMs);
          const [first, second] = edgeSites(edge);
          const readings = [
            { direction: "outbound", title: `↗ ${zh ? "出站" : "Out"}`, text: rate(outbound), y: -6 },
            { direction: "inbound", title: `↙ ${zh ? "入站" : "In"}`, text: rate(inbound), y: 15 },
          ];
          return (
            <g
              className="station-map-link"
              data-tone={edge.tone}
              data-selected={edge.id === selectedEdgeID}
              key={edge.id}
            >
              <g
                id={`${id}-link-${edge.id}`}
                transform={`translate(${edge.label.x} ${edge.label.y})`}
                role="button"
                tabIndex={0}
                aria-pressed={edge.id === selectedEdgeID}
                aria-label={`${edgeLabel(edge)}, ${stationLinkStatuses[edge.tone][lang]}, ${outboundLabel} ${first} → ${second} ${rate(outbound)}, ${inboundLabel} ${second} → ${first} ${rate(inbound)}, HTTP RTT ${rttText}, ${zh ? "丢包" : "Loss"} ${loss}`}
                onClick={() => onSelectEdge(edge.id)}
                onKeyDown={onActivateKey(() => onSelectEdge(edge.id))}
              >
                <rect
                  className="station-map-link-label"
                  x={-stationLinkLabel.width / 2}
                  y={-stationLinkLabel.height / 2}
                  {...stationLinkLabel}
                  rx={5}
                />
                <rect
                  className="station-map-link-indicator"
                  x={-stationLinkLabel.width / 2}
                  y={-16}
                  width={3}
                  height={32}
                  rx={1.5}
                />
                <title>{`${first} → ${second}  ${rate(outbound)}\n${second} → ${first}  ${rate(inbound)}`}</title>
                <path className="station-map-divider" d="M 34 -21 v 42 M -99 0 H 102" />
                {readings.map(({ direction, title, text, y }) => (
                  <g key={direction} data-direction={direction}>
                    <text className="station-map-direction-name" x={-99} y={y}>
                      {title}
                    </text>
                    {pendingTraffic && !paused && (
                      <circle className="station-map-sampling" aria-hidden="true" cx={-52} cy={y - 4} r={3.6} />
                    )}
                    <text textAnchor="end" x={25} y={y} data-muted={text === noSample}>
                      {text}
                    </text>
                  </g>
                ))}
                <text className="station-map-metric-label" x={42} y={-15}>
                  HTTP RTT
                </text>
                <text textAnchor="end" x={104} y={-4} data-muted={rttText === noSample}>
                  {rttText}
                </text>
                <text className="station-map-metric-label" x={42} y={16}>
                  {zh ? "丢包" : "Loss"}
                </text>
                <text textAnchor="end" x={104} y={16} data-muted="true">
                  {zh ? loss : "N/A"}
                </text>
              </g>
            </g>
          );
        })}
        {scene.cards.map((card) => {
          const name = siteLabel(card.id);
          return (
            <g
              className="station-map-card"
              id={`${id}-site-${card.id}`}
              data-active={selectedSiteID === card.id}
              key={card.id}
              transform={`translate(${card.x} ${card.y})`}
              role="button"
              tabIndex={0}
              aria-label={name}
              aria-pressed={selectedSiteID === card.id}
              onClick={() => onSelectSite(card.id)}
              onKeyDown={onActivateKey(() => onSelectSite(card.id))}
            >
              <title>{name}</title>
              <rect className="station-map-device" width={stationCard.width} height={stationCard.height} rx={8} />
              <rect className="station-map-device-icon" x={14} y={14} width={30} height={30} rx={5} />
              <Server x={21} y={21} size={16} aria-hidden="true" />
              <text className="station-map-device-name" x={53} y={33}>
                {fitLabel(name, 136, 14)}
              </text>
              <line x1={14} x2={186} y1={54} y2={54} className="station-map-divider" />
              <rect className="station-map-port" x={14} y={69} width={6} height={6} rx={1} />
              <text className="station-map-device-meta" x={27} y={76}>
                {fitLabel(
                  zh
                    ? `${card.members.length} 个节点 · ${card.localPaths} 条站内观测`
                    : `${card.members.length} nodes · ${card.localPaths} local reports`,
                  165,
                  11,
                )}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}

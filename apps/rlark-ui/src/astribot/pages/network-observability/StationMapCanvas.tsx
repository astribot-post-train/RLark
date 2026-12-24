import type { RefObject } from "react";
import { Server } from "lucide-react";
import { onActivateKey } from "../../components/activateKey";
import { bilingual, type ZhEn } from "../../i18n";
import { stationLinkRates } from "../../lib/stationTelemetry";
import { stationLinkTrafficPending, type StationLinkHistory } from "./linkHistory";
import { fitLabel } from "./fitLabel";
import { linkFormatters, linkWords, stationLinkStatuses } from "./linkText";
import type { StationLinkRow } from "./stationMap";
import { stationCard, stationLinkLabel, type StationMapEdge, type StationMapVertex } from "./stationMapLayout";

type Props = {
  id: string;
  canvasRef: RefObject<HTMLDivElement | null>;
  scene: { width: number; height: number; cards: StationMapVertex[] };
  links: StationLinkRow[];
  history?: StationLinkHistory;
  now: number;
  paused: boolean;
  zh: boolean;
  renderScale: number;
  selectedLinkID?: string;
  selectedSiteID?: string;
  siteLabel: (site: string) => string;
  onSelectLink: (linkID: string) => void;
  onSelectSite: (site: string) => void;
};

const samplingLabels: Record<"paused" | "live", ZhEn> = {
  paused: ["待采样", "Pending"],
  live: ["采样中", "Sampling"],
};

const lossLabel: ZhEn = ["丢包", "Loss"];

// Where the columns of a link's label begin and end, from the middle of stationLinkLabel.
const labelColumns = { rateName: -99, sampling: -52, rateEnd: 25, probeName: 42, probeEnd: 104 };

const hasTraffic = ({ paths }: StationMapEdge) =>
  paths.some((path) => {
    const { upload, download } = stationLinkRates(path);
    return (upload ?? 0) > 0 || (download ?? 0) > 0;
  });

function LinkWire({
  edge,
  selected,
  paused,
  onSelect,
}: {
  edge: StationMapEdge;
  selected: boolean;
  paused: boolean;
  onSelect: () => void;
}) {
  const { d, label, anchor } = edge;
  const labelMoved = Math.hypot(label.x - anchor.x, label.y - anchor.y) > 11;
  return (
    <g
      className="station-map-connection"
      data-tone={edge.tone}
      data-selected={selected}
      data-moving={!paused && hasTraffic(edge)}
    >
      <path className="station-map-wire" d={d} />
      <path className="station-map-wire-motion" d={d} />
      <path className="station-map-hit" d={d} onClick={onSelect} />
      {labelMoved && (
        <path
          className="station-map-leader"
          d={`M ${anchor.x} ${anchor.y} L ${label.x} ${label.y}`}
        />
      )}
    </g>
  );
}

/** What the label of a link says. A link whose first counters wait for a second reading has no rate yet. */
function linkTexts(link: StationLinkRow, trafficPending: boolean, paused: boolean, zh: boolean) {
  const t = bilingual(zh);
  const { rate, rtt } = linkFormatters(zh);
  const { edge, sites: [first, second], label } = link;
  const noSample = t(...linkWords.noSample);
  const noRate = trafficPending ? t(...samplingLabels[paused ? "paused" : "live"]) : noSample;
  const outbound = rate(link.outbound, noRate);
  const inbound = rate(link.inbound, noRate);
  const roundTrip = rtt(link.maxRttMs, noSample);
  const description = [
    label,
    t(...stationLinkStatuses[edge.tone]),
    `${t(...linkWords.outbound)} ${first} → ${second} ${outbound}`,
    `${t(...linkWords.inbound)} ${second} → ${first} ${inbound}`,
    `HTTP RTT ${roundTrip}`,
    `${t(...lossLabel)} ${t(...linkWords.lossNotMeasured)}`,
  ].join(", ");
  const title = `${first} → ${second}  ${outbound}\n${second} → ${first}  ${inbound}`;
  return { outbound, inbound, roundTrip, description, title };
}

function LinkRate({ direction, name, text, missing, sampling, y }: {
  direction: "outbound" | "inbound";
  name: string;
  text: string;
  missing: boolean;
  sampling: boolean;
  y: number;
}) {
  return (
    <g data-direction={direction}>
      <text className="station-map-direction-name" x={labelColumns.rateName} y={y}>
        {name}
      </text>
      {sampling && (
        <circle className="station-map-sampling" aria-hidden="true" cx={labelColumns.sampling} cy={y - 4} r={3.6} />
      )}
      <text textAnchor="end" x={labelColumns.rateEnd} y={y} data-muted={missing}>
        {text}
      </text>
    </g>
  );
}

function LinkProbe({ text, missing, zh }: { text: string; missing: boolean; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <>
      <text className="station-map-metric-label" x={labelColumns.probeName} y={-15}>
        HTTP RTT
      </text>
      <text textAnchor="end" x={labelColumns.probeEnd} y={-4} data-muted={missing}>
        {text}
      </text>
      <text className="station-map-metric-label" x={labelColumns.probeName} y={16}>
        {t(...lossLabel)}
      </text>
      <text textAnchor="end" x={labelColumns.probeEnd} y={16} data-muted="true">
        {t("未采集", "N/A")}
      </text>
    </>
  );
}

function LinkLabel({
  id, link, selected, trafficPending, paused, zh, onSelect,
}: {
  id: string;
  link: StationLinkRow;
  selected: boolean;
  trafficPending: boolean;
  paused: boolean;
  zh: boolean;
  onSelect: () => void;
}) {
  const t = bilingual(zh);
  const { edge } = link;
  const texts = linkTexts(link, trafficPending, paused, zh);
  const rate = (direction: "outbound" | "inbound") => ({
    direction,
    text: texts[direction],
    missing: link[direction] === undefined && !trafficPending,
    sampling: trafficPending && !paused,
  });
  const left = -stationLinkLabel.width / 2;
  return (
    <g className="station-map-link" data-tone={edge.tone} data-selected={selected}>
      <g
        id={`${id}-link-${edge.id}`}
        transform={`translate(${edge.label.x} ${edge.label.y})`}
        role="button"
        tabIndex={0}
        aria-pressed={selected}
        aria-label={texts.description}
        onClick={onSelect}
        onKeyDown={onActivateKey(onSelect)}
      >
        <rect
          className="station-map-link-label"
          x={left}
          y={-stationLinkLabel.height / 2}
          {...stationLinkLabel}
          rx={5}
        />
        <rect className="station-map-link-indicator" x={left} y={-16} width={3} height={32} rx={1.5} />
        <title>{texts.title}</title>
        <path className="station-map-divider" d="M 34 -21 v 42 M -99 0 H 102" />
        <LinkRate {...rate("outbound")} name={`↗ ${t("出站", "Out")}`} y={-6} />
        <LinkRate {...rate("inbound")} name={`↙ ${t("入站", "In")}`} y={15} />
        <LinkProbe text={texts.roundTrip} missing={link.maxRttMs === undefined} zh={zh} />
      </g>
    </g>
  );
}

function SiteCard({
  id,
  card,
  name,
  selected,
  zh,
  onSelect,
}: {
  id: string;
  card: StationMapVertex;
  name: string;
  selected: boolean;
  zh: boolean;
  onSelect: () => void;
}) {
  const summary = bilingual(zh)(
    `${card.members.length} 个节点 · ${card.localPaths} 条站内观测`,
    `${card.members.length} nodes · ${card.localPaths} local reports`,
  );
  return (
    <g
      className="station-map-card"
      id={`${id}-site-${card.id}`}
      data-active={selected}
      transform={`translate(${card.x} ${card.y})`}
      role="button"
      tabIndex={0}
      aria-label={name}
      aria-pressed={selected}
      onClick={onSelect}
      onKeyDown={onActivateKey(onSelect)}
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
        {fitLabel(summary, 165, 11)}
      </text>
    </g>
  );
}

export function StationMapCanvas({
  id, canvasRef, scene, links, history, now, paused, zh, renderScale,
  selectedLinkID, selectedSiteID, siteLabel, onSelectLink, onSelectSite,
}: Props) {
  const t = bilingual(zh);
  return (
    <div
      className="station-map-canvas"
      ref={canvasRef}
      tabIndex={0}
      aria-label={t("全局拓扑，可滚动", "Global topology, scrollable")}
    >
      <svg
        style={{
          width: `${(scene.width * renderScale).toFixed(1)}px`,
          aspectRatio: `${scene.width} / ${scene.height}`,
        }}
        viewBox={`0 0 ${scene.width} ${scene.height}`}
        role="group"
        aria-label={t("站点及站间链路", "Sites and inter-site links")}
      >
        <defs>
          <pattern id={`${id}-grid`} width="20" height="20" patternUnits="userSpaceOnUse">
            <circle cx="1" cy="1" r=".8" className="station-map-dot" />
          </pattern>
        </defs>
        <rect width={scene.width} height={scene.height} fill={`url(#${id}-grid)`} />
        {links.map(({ edge }) => (
          <LinkWire
            key={edge.id}
            edge={edge}
            selected={edge.id === selectedLinkID}
            paused={paused}
            onSelect={() => onSelectLink(edge.id)}
          />
        ))}
        {links.map((link) => (
          <LinkLabel
            key={link.edge.id}
            id={id}
            link={link}
            selected={link.edge.id === selectedLinkID}
            trafficPending={
              link.traffic === undefined && stationLinkTrafficPending(history?.get(link.edge.id), now)
            }
            paused={paused}
            zh={zh}
            onSelect={() => onSelectLink(link.edge.id)}
          />
        ))}
        {scene.cards.map((card) => (
          <SiteCard
            key={card.id}
            id={id}
            card={card}
            name={siteLabel(card.id)}
            selected={card.id === selectedSiteID}
            zh={zh}
            onSelect={() => onSelectSite(card.id)}
          />
        ))}
      </svg>
    </div>
  );
}

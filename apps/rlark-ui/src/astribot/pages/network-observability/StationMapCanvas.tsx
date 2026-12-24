import { Server } from "lucide-react";
import { onActivateKey } from "../../components/activateKey";
import { bilingual, type ZhEn } from "../../i18n";
import { stationLinkRates } from "../../lib/stationTelemetry";
import { stationLinkTrafficPending, type StationLinkHistory } from "./linkHistory";
import { fitLabel } from "./fitLabel";
import { linkFormatters, linkWords, stationLinkStatuses } from "./linkText";
import type { StationLinkRow } from "./stationMap";
import type { StationMapIDs } from "./stationMapIDs";
import { stationCard, stationLinkLabel, type StationMapEdge, type StationMapVertex } from "./stationMapLayout";
import type { StationMapScale } from "./useStationMapScale";
import type { StationMapSelection } from "./useStationMapSelection";

type Props = {
  ids: StationMapIDs;
  scene: { width: number; height: number; cards: StationMapVertex[] };
  links: StationLinkRow[];
  selection: StationMapSelection;
  scale: Pick<StationMapScale, "canvasRef" | "renderScale">;
  history?: StationLinkHistory;
  now: number;
  paused: boolean;
  zh: boolean;
  siteLabel: (site: string) => string;
};

const samplingLabels: Record<"paused" | "live", ZhEn> = {
  paused: ["待采样", "Pending"],
  live: ["采样中", "Sampling"],
};

const lossLabel: ZhEn = ["丢包", "Loss"];

// Where the columns of a link's label begin and end and the baselines of its rows, from the middle of stationLinkLabel.
const labelColumns = { rateName: -99, sampling: -52, rateEnd: 25, divider: 34, probeName: 42, probeEnd: 104, lineEnd: 102 };
const labelRows = { outbound: -6, inbound: 15, rttName: -15, rtt: -4, loss: 16 };
const labelIndicator = { width: 3, height: 32 };
const labelDividerHeight = 42;
// One line between the rates and the probe, and one between the two rates that runs on under the RTT.
const labelDividers = [
  `M ${labelColumns.divider} ${-labelDividerHeight / 2} v ${labelDividerHeight}`,
  `M ${labelColumns.rateName} 0 H ${labelColumns.lineEnd}`,
].join(" ");

// Where the parts of a site's card stand, from its top left corner. Its icon, line and port keep inset from the edges.
const cardInset = 14;
const cardIcon = { box: 30, glyph: 16 };
const cardName = { x: 53, y: 33, width: 136, fontSize: 14 };
const cardDividerY = 54;
const cardPort = { y: 69, size: 6 };
const cardSummary = { x: 27, y: 76, width: 165, fontSize: 11 };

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

function LinkRate({ direction, name, text, missing, sampling }: {
  direction: "outbound" | "inbound";
  name: string;
  text: string;
  missing: boolean;
  sampling: boolean;
}) {
  const y = labelRows[direction];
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
      <text className="station-map-metric-label" x={labelColumns.probeName} y={labelRows.rttName}>
        HTTP RTT
      </text>
      <text textAnchor="end" x={labelColumns.probeEnd} y={labelRows.rtt} data-muted={missing}>
        {text}
      </text>
      <text className="station-map-metric-label" x={labelColumns.probeName} y={labelRows.loss}>
        {t(...lossLabel)}
      </text>
      <text textAnchor="end" x={labelColumns.probeEnd} y={labelRows.loss} data-muted="true">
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
        id={id}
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
        <rect
          className="station-map-link-indicator"
          x={left}
          y={-labelIndicator.height / 2}
          {...labelIndicator}
          rx={labelIndicator.width / 2}
        />
        <title>{texts.title}</title>
        <path className="station-map-divider" d={labelDividers} />
        <LinkRate {...rate("outbound")} name={`↗ ${t("出站", "Out")}`} />
        <LinkRate {...rate("inbound")} name={`↙ ${t("入站", "In")}`} />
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
  const glyphAt = cardInset + (cardIcon.box - cardIcon.glyph) / 2;
  return (
    <g
      className="station-map-card"
      id={id}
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
      <rect className="station-map-device-icon" x={cardInset} y={cardInset} width={cardIcon.box} height={cardIcon.box} rx={5} />
      <Server x={glyphAt} y={glyphAt} size={cardIcon.glyph} aria-hidden="true" />
      <text className="station-map-device-name" x={cardName.x} y={cardName.y}>
        {fitLabel(name, cardName.width, cardName.fontSize)}
      </text>
      <line
        className="station-map-divider"
        x1={cardInset}
        x2={stationCard.width - cardInset}
        y1={cardDividerY}
        y2={cardDividerY}
      />
      <rect className="station-map-port" x={cardInset} y={cardPort.y} width={cardPort.size} height={cardPort.size} rx={1} />
      <text className="station-map-device-meta" x={cardSummary.x} y={cardSummary.y}>
        {fitLabel(summary, cardSummary.width, cardSummary.fontSize)}
      </text>
    </g>
  );
}

export function StationMapCanvas({
  ids, scene, links, selection, scale: { canvasRef, renderScale }, history, now, paused, zh, siteLabel,
}: Props) {
  const t = bilingual(zh);
  const { width, height, cards } = scene;
  const linkProps = ({ edge }: StationLinkRow) => ({
    selected: edge.id === selection.link?.edge.id,
    paused,
    onSelect: () => selection.selectLink(edge.id),
  });
  return (
    <div
      className="station-map-canvas"
      ref={canvasRef}
      tabIndex={0}
      aria-label={t("全局拓扑，可滚动", "Global topology, scrollable")}
    >
      <svg
        style={{ width: `${(width * renderScale).toFixed(1)}px`, aspectRatio: `${width} / ${height}` }}
        viewBox={`0 0 ${width} ${height}`}
        role="group"
        aria-label={t("站点及站间链路", "Sites and inter-site links")}
      >
        <defs>
          <pattern id={ids.grid} width="20" height="20" patternUnits="userSpaceOnUse">
            <circle cx="1" cy="1" r=".8" className="station-map-dot" />
          </pattern>
        </defs>
        <rect width={width} height={height} fill={`url(#${ids.grid})`} />
        {links.map((link) => (
          <LinkWire key={link.edge.id} edge={link.edge} {...linkProps(link)} />
        ))}
        {links.map((link) => (
          <LinkLabel
            key={link.edge.id}
            id={ids.link(link.edge.id)}
            link={link}
            trafficPending={
              link.traffic === undefined && stationLinkTrafficPending(history?.get(link.edge.id), now)
            }
            zh={zh}
            {...linkProps(link)}
          />
        ))}
        {cards.map((card) => (
          <SiteCard
            key={card.id}
            id={ids.site(card.id)}
            card={card}
            name={siteLabel(card.id)}
            selected={card.id === selection.site?.id}
            zh={zh}
            onSelect={() => selection.selectSite(card.id)}
          />
        ))}
      </svg>
    </div>
  );
}

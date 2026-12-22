import { useId, useRef } from "react";
import { Radio, Router, Server, type LucideIcon } from "lucide-react";
import { bilingual } from "../../i18n";
import type {
  StationMember,
  StationNodeRoute,
  StationSegment,
} from "../../lib/stationOverview";
import {
  buildStationRouteGraph,
  stationGraphLink,
} from "../../lib/stationRouteGraph";
import { FullscreenButton } from "./FullscreenButton";
import { probeFailedLabel, stationLinkStatuses, type LabelPair } from "./stationMap";
import "./station-route-graph.css";

const toneLabels: Record<string, LabelPair> = {
  peer: ["WireGuard 有上报", "WireGuard reported"],
  failed: probeFailedLabel,
  stale: stationLinkStatuses.stale,
  unknown: ["分段待确认", "Unconfirmed segment"],
};

const rolePrefixes: Record<Role, LabelPair> = {
  relay: ["中继 · ", "Relay · "],
  source: ["来源 · ", "Source · "],
  target: ["", ""],
};

const cardHeight = 48;
const labelWidth = 166;
const width = 1012;
const height = 132;
const maxScale = 1.15;

const boxes = {
  source: { x: 16, y: 42, width: 154 },
  relay: { x: 388, y: 42, width: 153 },
  target: { x: 758, y: 24, width: 238 },
};
type Role = keyof typeof boxes;

type Formats = {
  formatRate: (value: number) => string;
  formatRtt: (value: number) => string;
  zh: boolean;
};

/** Where the wire from one card to another runs, and where it ends. */
function wireBetween(from: Role, to: Role) {
  const x = boxes[from].x + boxes[from].width;
  const y = boxes[from].y + cardHeight / 2;
  const endX = boxes[to].x;
  const endY = boxes[to].y + cardHeight / 2;
  const bendX = x + (from === "source" && to === "target" ? 78 : 38);
  return { d: `M ${x} ${y} H ${bendX} V ${endY} H ${endX - 4}`, endX, endY };
}

function RouteWire({ name, link, wire }: {
  name: string;
  link: ReturnType<typeof stationGraphLink>;
  wire: ReturnType<typeof wireBetween>;
}) {
  const { d, endX, endY } = wire;
  return (
    <g data-tone={link.tone} className="station-graph-edge">
      <title>{name}</title>
      <path className="station-graph-wire" d={d} />
      {link.movingOut && <path className="station-graph-motion station-graph-out" d={d} />}
      {link.movingIn && <path className="station-graph-motion station-graph-in" d={d} />}
      <path
        className="station-graph-wire"
        d={`M ${endX - 9} ${endY - 4} l 5 4 l -5 4`}
      />
    </g>
  );
}

function RouteWireLabel({ name, link, wire, formatRate, formatRtt, zh }: Formats & {
  name: string;
  link: ReturnType<typeof stationGraphLink>;
  wire: ReturnType<typeof wireBetween>;
}) {
  const t = bilingual(zh);
  const { tone, upload, download, responseUs } = link;
  const rate = (value?: number) => (value === undefined ? "—" : formatRate(value));
  const status = () => {
    if (tone !== "peer") return t(...toneLabels[tone]);
    return responseUs === undefined
      ? t("无 HTTP RTT", "No HTTP RTT")
      : `HTTP ${formatRtt(responseUs / 1000)}`;
  };
  return (
    <foreignObject
      x={wire.endX - labelWidth - 10}
      y={wire.endY - 44}
      width={labelWidth}
      height={38}
    >
      <div className="station-graph-edge-label" data-tone={tone} title={name}>
        <strong>{status()}</strong>
        <span>
          <span aria-label={t("上传速率", "Upload rate")}>↑ {rate(upload)}</span>
          <span aria-label={t("下载速率", "Download rate")}>↓ {rate(download)}</span>
        </span>
      </div>
    </foreignObject>
  );
}

function RouteCard({ member, role, icon: Icon, detail }: {
  member: StationMember;
  role: Role;
  icon: LucideIcon;
  detail: string;
}) {
  return (
    <foreignObject {...boxes[role]} height={cardHeight}>
      <div className="station-graph-node" data-role={role} title={member.id}>
        <Icon size={15} aria-hidden="true" />
        <span>
          <strong>{member.node}</strong>
          <small>{detail}</small>
        </span>
      </div>
    </foreignObject>
  );
}

export function StationRouteGraph({ source, route, labelCluster, paused, ...formats }: Formats & {
  source: StationMember;
  route: StationNodeRoute;
  labelCluster: (id: string) => string;
  paused: boolean;
}) {
  const t = bilingual(formats.zh);
  const id = useId();
  const graphRef = useRef<HTMLElement>(null);
  const { edges, relays } = buildStationRouteGraph([route]);
  const roleOf = ({ id }: StationSegment["source"]): Role => {
    if (id === source.id) return "source";
    return id === route.target.id ? "target" : "relay";
  };
  const wires = [...edges].map(([key, { segment }]) => ({
    key,
    name: `${segment.source.node} → ${segment.target.node}`,
    link: stationGraphLink(segment, paused),
    wire: wireBetween(roleOf(segment.source), roleOf(segment.target)),
  }));
  const cardDetail = (member: StationMember, role: Role) =>
    t(...rolePrefixes[role]) + labelCluster(member.cluster);
  const pathNote =
    route.kind === "unknown" ? t(" · 路径待确认", " · Path unconfirmed") : "";
  return (
    <section
      ref={graphRef}
      className="station-route-graph"
      aria-label={t("机器人路径拓扑", "Robot path topology")}
    >
      <header>
        <h4>{t("路径拓扑", "Path topology")}</h4>
        <div className="station-graph-legend">
          {Object.entries(toneLabels).map(([tone, text]) => (
            <span key={tone}>
              <i data-tone={tone} />
              {t(...text)}
            </span>
          ))}
        </div>
        <FullscreenButton target={graphRef} className="netobs-btn" zh={formats.zh} />
      </header>
      <div
        className="station-graph-scroll"
        tabIndex={0}
        role="region"
        aria-label={t("可滚动拓扑图", "Scrollable topology")}
      >
        <svg
          viewBox={`0 0 ${width} ${height}`}
          style={{
            aspectRatio: `${width} / ${height}`,
            maxWidth: `${width * maxScale}px`,
          }}
          role="group"
          aria-label={t("来源、网关和目标节点", "Source, gateways, and destinations")}
        >
          <defs>
            <pattern id={`${id}-dots`} width="15" height="15" patternUnits="userSpaceOnUse">
              <circle cx="1" cy="1" r=".85" className="station-graph-dot" />
            </pattern>
          </defs>
          <rect width={width} height={height} fill={`url(#${id}-dots)`} />
          {wires.map(({ key, ...wire }) => <RouteWire key={key} {...wire} />)}
          {wires.map(({ key, ...wire }) => <RouteWireLabel key={key} {...wire} {...formats} />)}
          <RouteCard
            member={source}
            role="source"
            icon={source.robot ? Radio : Server}
            detail={cardDetail(source, "source")}
          />
          {relays.map((relay) => (
            <RouteCard
              key={relay.id}
              member={relay}
              role="relay"
              icon={Router}
              detail={cardDetail(relay, "relay")}
            />
          ))}
          <RouteCard
            member={route.target}
            role="target"
            icon={Server}
            detail={cardDetail(route.target, "target") + pathNote}
          />
        </svg>
      </div>
    </section>
  );
}

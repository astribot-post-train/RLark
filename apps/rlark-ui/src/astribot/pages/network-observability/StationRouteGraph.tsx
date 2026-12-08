import { useId, useRef } from "react";
import { ArrowRight, Radio, Router, Scan, Server } from "lucide-react";
import type {
  StationMember,
  StationNodeRoute,
  StationSegment,
} from "../../lib/stationOverview";
import {
  buildStationRouteGraph,
  stationGraphLink,
} from "../../lib/stationRouteGraph";
import "./station-route-graph.css";

type Props = {
  source: StationMember;
  routes: StationNodeRoute[];
  selected: StationNodeRoute | undefined;
  select: (id: string) => void;
  labelCluster: (id: string) => string;
  formatRate: (value: number) => string;
  formatRtt: (value: number) => string;
  zh: boolean;
  paused: boolean;
};

const cardHeight = 48;
const rowHeight = 64;
const labelWidth = 166;
const width = 1012;
// Keep node cards and labels from being magnified past their design size on
// wide panels; the graph then centers instead of stretching.
const maxScale = 1.15;

export function StationRouteGraph({
  source,
  routes,
  selected,
  select,
  labelCluster,
  formatRate,
  formatRtt,
  zh,
  paused,
}: Props) {
  const id = useId();
  const graphRef = useRef<HTMLElement>(null);
  const graph = buildStationRouteGraph(routes);
  const height = Math.max(132, routes.length * rowHeight + 16);
  const origin = {
    x: 16,
    y: Math.min((height - cardHeight) / 2, 130),
    width: 154,
  };
  const endpoints = new Map(
    routes.map(({ target }, index) => [
      target.id,
      { x: 758, y: index * rowHeight + 24, width: 238 },
    ]),
  );
  const relays = new Map(
    graph.relays.map((relay, index) => [
      relay.id,
      {
        x: 388,
        y: (index + 1) * (height / (graph.relays.length + 1)) - cardHeight / 2,
        width: 153,
      },
    ]),
  );
  const relayTargets = new Map(
    routes
      .filter(({ kind, target }) => kind === "direct" && relays.has(target.id))
      .map((route) => [route.target.id, route]),
  );
  const position = (
    member: StationMember,
    columns: Map<string, typeof origin>,
  ) => columns.get(member.id)!;
  const labels = (segment: StationSegment) => {
    const state = stationGraphLink(segment, paused);
    const { tone, upload, download, responseUs } = state;
    const status =
      tone === "unknown"
        ? zh
          ? "分段待确认"
          : "Unconfirmed segment"
        : tone === "stale"
          ? zh
            ? "上报过期"
            : "Stale report"
          : tone === "failed"
            ? zh
              ? "探测失败"
              : "Probe failed"
            : responseUs !== undefined
              ? `HTTP ${formatRtt(responseUs / 1000)}`
              : zh
                ? "无 HTTP RTT"
                : "No HTTP RTT";
    return {
      ...state,
      status,
      uploadText: upload === undefined ? "—" : formatRate(upload),
      downloadText: download === undefined ? "—" : formatRate(download),
    };
  };
  const links = [...graph.edges].map(([key, { segment, destinations }]) => {
    const fromSource = segment.source.id === source.id;
    const toRelay = fromSource && relays.has(segment.target.id);
    const a = fromSource ? origin : position(segment.source, relays);
    const b = position(segment.target, toRelay ? relays : endpoints);
    const x = a.x + a.width;
    const y = a.y + cardHeight / 2;
    const endY = b.y + cardHeight / 2;
    const bendX = x + (fromSource && !toRelay ? 78 : 38);
    return {
      key,
      name: `${segment.source.node} → ${segment.target.node}`,
      endX: b.x,
      endY,
      d: `M ${x} ${y} H ${bendX} V ${endY} H ${b.x - 4}`,
      active: !!selected && destinations.has(selected.target.id),
      ...labels(segment),
    };
  });
  const badge = (
    member: StationMember,
    box: typeof origin,
    kind: "source" | "relay" | "target",
    route?: StationNodeRoute,
  ) => {
    const Icon =
      kind === "relay"
        ? Router
        : kind === "source" && member.robot
          ? Radio
          : Server;
    const prefix =
      kind === "relay"
        ? zh
          ? "中继 · "
          : "Relay · "
        : kind === "source"
          ? zh
            ? "来源 · "
            : "Source · "
          : "";
    const content = (
      <>
        <Icon size={15} aria-hidden="true" />
        <span>
          <strong>{member.node}</strong>
          <small>
            {prefix}
            {labelCluster(member.cluster)}
            {route?.kind === "unknown" &&
              (zh ? " · 路径待确认" : " · Path unconfirmed")}
          </small>
        </span>
      </>
    );
    return (
      <foreignObject
        key={`${kind}/${member.id}`}
        x={box.x}
        y={box.y}
        width={box.width}
        height={cardHeight}
      >
        {route ? (
          <button
            type="button"
            className="station-graph-node"
            data-role={kind}
            aria-pressed={selected?.target.id === member.id}
            title={member.id}
            onClick={() => select(member.id)}
          >
            {content}
          </button>
        ) : (
          <div
            className="station-graph-node"
            data-role={kind}
            title={member.id}
          >
            {content}
          </div>
        )}
      </foreignObject>
    );
  };
  const toggleFullscreen = () => {
    if (document.fullscreenElement === graphRef.current)
      void document.exitFullscreen().catch(() => {});
    else void graphRef.current?.requestFullscreen?.().catch(() => {});
  };
  return (
    <section
      ref={graphRef}
      className="station-route-graph"
      data-dense={routes.length > 4}
      aria-label={zh ? "机器人路径拓扑" : "Robot path topology"}
    >
      <header>
        <h4>{zh ? "路径拓扑" : "Path topology"}</h4>
        <div className="station-graph-legend">
          <span>
            <i data-tone="peer" />
            {zh ? "WireGuard 有上报" : "WireGuard reported"}
          </span>
          <span>
            <i data-tone="failed" />
            {zh ? "探测失败" : "Probe failed"}
          </span>
          <span>
            <i data-tone="stale" />
            {zh ? "上报过期" : "Stale report"}
          </span>
          <span>
            <i data-tone="unknown" />
            {zh ? "分段待确认" : "Unconfirmed segment"}
          </span>
        </div>
        {document.fullscreenEnabled && (
          <button
            type="button"
            className="netobs-btn"
            onClick={toggleFullscreen}
          >
            <Scan size={15} aria-hidden="true" />
            {zh ? "全屏" : "Fullscreen"}
          </button>
        )}
      </header>
      <div
        className="station-graph-scroll"
        tabIndex={0}
        role="region"
        aria-label={zh ? "可滚动拓扑图" : "Scrollable topology"}
      >
        <svg
          viewBox={`0 0 ${width} ${height}`}
          style={{
            aspectRatio: `${width} / ${height}`,
            maxWidth: `${width * maxScale}px`,
          }}
          role="group"
          aria-label={
            zh ? "来源、网关和目标节点" : "Source, gateways, and destinations"
          }
        >
          <defs>
            <pattern
              id={`${id}-dots`}
              width="15"
              height="15"
              patternUnits="userSpaceOnUse"
            >
              <circle cx="1" cy="1" r=".85" className="station-graph-dot" />
            </pattern>
          </defs>
          <rect width={width} height={height} fill={`url(#${id}-dots)`} />
          {links.map(
            ({
              key,
              name,
              tone,
              active,
              d,
              movingOut,
              movingIn,
              endX,
              endY,
            }) => (
              <g
                key={key}
                data-tone={tone}
                data-highlight={active}
                className="station-graph-edge"
              >
                <title>{name}</title>
                <path className="station-graph-wire" d={d} />
                {movingOut && (
                  <path
                    className="station-graph-motion station-graph-out"
                    d={d}
                  />
                )}
                {movingIn && (
                  <path
                    className="station-graph-motion station-graph-in"
                    d={d}
                  />
                )}
                <path
                  className="station-graph-wire"
                  d={`M ${endX - 9} ${endY - 4} l 5 4 l -5 4`}
                />
              </g>
            ),
          )}
          {links.map(
            ({
              key,
              name,
              tone,
              active,
              endX,
              endY,
              status,
              uploadText,
              downloadText,
            }) => (
              <foreignObject
                key={key}
                x={endX - labelWidth - 10}
                y={endY - 44}
                width={labelWidth}
                height={38}
              >
                <div
                  className="station-graph-edge-label"
                  data-tone={tone}
                  data-highlight={active}
                  title={name}
                >
                  <strong>{status}</strong>
                  <span>
                    <span aria-label={zh ? "上传速率" : "Upload rate"}>
                      ↑ {uploadText}
                    </span>
                    <span aria-label={zh ? "下载速率" : "Download rate"}>
                      ↓ {downloadText}
                    </span>
                  </span>
                </div>
              </foreignObject>
            ),
          )}
          {badge(source, origin, "source")}
          {graph.relays.map((relay) =>
            badge(
              relay,
              position(relay, relays),
              "relay",
              relayTargets.get(relay.id),
            ),
          )}
          {routes
            .filter(({ target }) => !relayTargets.has(target.id))
            .map((route) =>
              badge(
                route.target,
                position(route.target, endpoints),
                "target",
                route,
              ),
            )}
        </svg>
      </div>
      {selected && (
        <div className="station-graph-inspector">
          <strong>
            {source.node} <ArrowRight size={13} aria-hidden="true" />{" "}
            {selected.target.node}
          </strong>
          {selected.segments.map((segment) => {
            const { tone, status, uploadText, downloadText } = labels(segment);
            return (
              <div
                className="station-graph-inspector-hop"
                key={segment.target.id}
              >
                <span>
                  {segment.source.node} → {segment.target.node}
                </span>
                <span data-tone={tone}>{status}</span>
                <span aria-label={zh ? "上传速率" : "Upload rate"}>
                  ↑ {uploadText}
                </span>
                <span aria-label={zh ? "下载速率" : "Download rate"}>
                  ↓ {downloadText}
                </span>
              </div>
            );
          })}
          {!selected.segments.length && (
            <span className="station-muted">
              {zh ? "暂无分段观测" : "No segment observations"}
            </span>
          )}
        </div>
      )}
    </section>
  );
}

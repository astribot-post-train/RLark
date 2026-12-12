import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
} from "react";
import {
  ArrowDown,
  ArrowRight,
  X,
  Maximize,
  Minus,
  Plus,
  Scan,
  Server,
} from "lucide-react";
import type {
  stationClusterLabels,
  StationMember,
} from "../../lib/stationOverview";
import {
  stationLinkRates,
  type StationTelemetryPath,
} from "../../lib/stationTelemetry";
import { fitLabel } from "./model";
import {
  buildStationMap,
  stationCard,
  stationLinkLabel,
  stationLinkDistribution,
  stationLinkMetrics,
  stationDisplayDirection,
  stationLinkNeedsAttention,
  stationLinkPriority,
  stationLinkStatuses,
  stationLinkTrafficPending,
  stationMapTone,
  type StationMapTone,
  type StationLinkHistory,
} from "./stationMap";
import { StationLinkHealth, StationLinkTrends } from "./StationLinkCharts";
import {
  LinkMetricBar,
  StationLinkDistribution,
} from "./StationLinkDistribution";
import { StationSiteNetwork } from "./StationSiteNetwork";
import "./station-map.css";

export type StationNodeSelection = {
  source?: string;
  reverse?: boolean;
  target?: string;
  site?: string;
};

function rateLabel(value: number | undefined, zh: boolean) {
  if (value === undefined) return "—";
  const units = [
    ["GiB", 1024 ** 3],
    ["MiB", 1024 ** 2],
    ["KiB", 1024],
    ["B", 1],
  ] as const;
  const [unit, scale] = units.find(([, factor]) => value >= factor) ?? units[3];
  return `${(value / scale).toLocaleString(zh ? "zh-CN" : "en", { maximumFractionDigits: 1 })} ${unit}/s`;
}

export function StationMap({
  paths,
  stationPaths,
  members,
  history,
  now,
  inventory,
  labels,
  zh,
  paused,
  onInspect,
}: {
  paths: StationTelemetryPath[];
  stationPaths: StationTelemetryPath[];
  members: StationMember[];
  history?: StationLinkHistory;
  now: number;
  inventory: StationMember[];
  labels: ReturnType<typeof stationClusterLabels>;
  zh: boolean;
  paused: boolean;
  onInspect: (selection: StationNodeSelection) => void;
}) {
  const id = useId();
  const distributionID = `${id}-node-distribution`;
  const siteNetworkID = `${id}-site-network`;
  const mapRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLDivElement>(null);
  const [canvasWidth, setCanvasWidth] = useState(0);
  const inspector = useRef<HTMLElement>(null);
  const siteTrigger = useRef<SVGGElement>(null);
  const [alerts, setAlerts] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [selection, setSelection] = useState<{
    kind: "link" | "site";
    id: string;
  }>();
  const [pathKey, setPathKey] = useState("");
  const [zoom, setZoom] = useState(100);
  const scene = useMemo(
    () => buildStationMap(paths, "", "all", inventory),
    [paths, inventory],
  );
  const { linkMetrics, reversedEdges } = useMemo(() => {
    const sites = new Map(inventory.map(({ id, site }) => [id, site]));
    const positions = new Map(scene.cards.map((card) => [card.id, card]));
    const reversedEdges = new Set(
      scene.edges
        .filter(({ from, to }) => {
          const a = positions.get(from)!;
          const b = positions.get(to)!;
          return a.x > b.x || (a.x === b.x && a.y > b.y);
        })
        .map(({ id }) => id),
    );
    const linkMetrics = new Map(
      scene.edges.map((edge) => [
        edge.id,
        stationDisplayDirection(
          stationLinkMetrics(edge.paths, edge.from, sites),
          reversedEdges.has(edge.id),
        ),
      ]),
    );
    return { linkMetrics, reversedEdges };
  }, [scene, inventory]);
  const edges = alerts
    ? scene.edges.filter(({ tone }) => stationLinkNeedsAttention(tone))
    : scene.edges;
  const selected =
    selection?.kind === "link"
      ? edges.find((edge) => edge.id === selection.id)
      : undefined;
  const selectedSite =
    selection?.kind === "site"
      ? scene.cards.find((card) => card.id === selection.id)
      : undefined;
  const keyOf = (path: StationTelemetryPath) =>
    JSON.stringify([path.source, path.destination]);
  const selectedPath =
    selected?.paths.find((path) => keyOf(path) === pathKey) ??
    selected?.paths[0];
  const revealInspector = () => {
    if (window.matchMedia("(max-width: 1100px)").matches) {
      requestAnimationFrame(() =>
        inspector.current?.scrollIntoView({ block: "nearest" }),
      );
    }
  };
  const selectEdge = (edge: string, reveal = true) => {
    setSelection({ kind: "link", id: edge });
    setPathKey("");
    if (reveal) revealInspector();
  };

  const siteLabel = (key: string) =>
    key.startsWith("site:")
      ? labels.site(key.slice(5))
      : key.startsWith("cluster:")
        ? labels.cluster(key.slice(8))
        : zh
          ? "未解析对端"
          : "Unresolved peers";
  const edgeSites = (edge: NonNullable<typeof selected>) =>
    (reversedEdges.has(edge.id)
      ? [edge.to, edge.from]
      : [edge.from, edge.to]
    ).map(siteLabel);
  const edgeLabel = (edge: NonNullable<typeof selected>) =>
    edgeSites(edge).join(" ↔ ");
  const outboundLabel = zh ? "出站" : "Outbound";
  const inboundLabel = zh ? "入站" : "Inbound";
  const toneLabel = (tone: StationMapTone) =>
    stationLinkStatuses[tone][zh ? 0 : 1];
  const fmt = new Intl.NumberFormat(zh ? "zh-CN" : "en", {
    maximumFractionDigits: 2,
  });
  const rtt = (ms?: number) =>
    ms === undefined ? "—" : `${fmt.format(ms)} ms`;
  const loss = zh ? "未采集" : "Not measured";
  const noSample = zh ? "无样本" : "No sample";
  const sampling = paused
    ? zh
      ? "待采样"
      : "Pending"
    : zh
      ? "采样中"
      : "Sampling";
  const distribution = selected
    ? stationLinkDistribution(selected, inventory)
    : [];
  if (selected && reversedEdges.has(selected.id)) distribution.reverse();
  const chartRows = edges
    .map((edge) => ({ edge, ...linkMetrics.get(edge.id)! }))
    .sort(
      (a, b) =>
        (b.maxRttMs ?? -1) - (a.maxRttMs ?? -1) ||
        (b.traffic ?? -1) - (a.traffic ?? -1),
    );
  const attention = chartRows.filter(({ edge }) =>
    stationLinkNeedsAttention(edge.tone),
  );
  const observedLinks = (attention.length ? attention : [...chartRows])
    .sort(
      (a, b) =>
        stationLinkPriority(a.edge.tone) - stationLinkPriority(b.edge.tone),
    )
    .slice(0, 3);
  const visibleStats = expanded ? chartRows : chartRows.slice(0, 6);
  const maxTraffic = Math.max(
    0,
    ...chartRows.flatMap(({ outbound, inbound }) => [
      outbound ?? 0,
      inbound ?? 0,
    ]),
  );
  const maxRtt = Math.max(0, ...chartRows.map(({ maxRttMs }) => maxRttMs ?? 0));
  const fullScreen = () => {
    if (document.fullscreenElement === mapRef.current)
      void document.exitFullscreen().catch(() => {});
    else void mapRef.current?.requestFullscreen?.().catch(() => {});
  };
  const inspect = (target: StationNodeSelection) => {
    const open = () => onInspect(target);
    if (document.fullscreenElement === mapRef.current)
      void document.exitFullscreen().then(open, open);
    else open();
  };
  const selectedRates = selectedPath && stationLinkRates(selectedPath);
  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const measure = () => setCanvasWidth(canvas.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(canvas);
    return () => observer.disconnect();
  }, []);
  const fitScale = canvasWidth
    ? Math.min(1.2, Math.max(0.85, canvasWidth / scene.width))
    : 1;
  const renderScale = (fitScale * zoom) / 100;
  const textScale = Math.min(1, 1.2 / renderScale);

  const closeSite = () => {
    setSelection(undefined);
    requestAnimationFrame(() => siteTrigger.current?.focus());
  };
  const openSite = selectedSite?.id.startsWith("site:")
    ? selectedSite.id.slice(5)
    : undefined;

  return (
    <div
      className="station-map"
      ref={mapRef}
      data-paused={paused}
      style={{ "--station-map-ui-scale": textScale } as CSSProperties}
    >
      <div className="station-map-toolbar">
        <div className="station-map-filters">
          <span>
            {zh
              ? `${scene.cards.length} 个站点 · ${edges.length} 组站间链路`
              : `${scene.cards.length} sites · ${edges.length} inter-site links`}
          </span>
          <button
            type="button"
            aria-pressed={alerts}
            onClick={() => setAlerts(!alerts)}
          >
            {zh ? "仅看异常" : "Show issues only"}
          </button>
        </div>
        <div className="station-map-tools">
          <div
            className="station-map-zoom"
            role="group"
            aria-label={zh ? "缩放" : "Zoom"}
          >
            <button
              type="button"
              aria-label={zh ? "缩小" : "Zoom out"}
              disabled={zoom <= 60}
              onClick={() => setZoom((n) => n - 20)}
            >
              <Minus size={15} />
            </button>
            <button
              type="button"
              aria-label={zh ? "恢复默认缩放" : "Reset zoom"}
              onClick={() => setZoom(100)}
            >
              <Maximize size={14} />
              {zoom}%
            </button>
            <button
              type="button"
              aria-label={zh ? "放大" : "Zoom in"}
              disabled={zoom >= 180}
              onClick={() => setZoom((n) => n + 20)}
            >
              <Plus size={15} />
            </button>
          </div>
          {document.fullscreenEnabled && (
            <button type="button" onClick={fullScreen}>
              <Scan size={15} />
              {zh ? "全屏" : "Fullscreen"}
            </button>
          )}
        </div>
      </div>
      <div
        className="station-map-legend"
        role="group"
        aria-label={zh ? "站间链路颜色图例" : "Inter-site link color legend"}
      >
        <strong>{zh ? "链路状态" : "Link status"}</strong>
        <ul>
          {Object.entries(stationLinkStatuses).map(([tone, [cn, en]]) => (
            <li key={tone} data-tone={tone}>
              <i aria-hidden="true" />
              {zh ? cn : en}
            </li>
          ))}
        </ul>
        <small>
          {zh
            ? "按上报方向汇总，超过 2 分钟未更新标为过期。"
            : "Grouped by reported direction. Reports expire after 2 minutes."}
        </small>
      </div>
      <div className="station-map-body">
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
              <pattern
                id={`${id}-grid`}
                width="20"
                height="20"
                patternUnits="userSpaceOnUse"
              >
                <circle cx="1" cy="1" r=".8" className="station-map-dot" />
              </pattern>
            </defs>
            <rect
              width={scene.width}
              height={scene.height}
              fill={`url(#${id}-grid)`}
            />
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
                  data-selected={edge.id === selected?.id}
                  data-moving={moving}
                  key={edge.id}
                >
                  <path className="station-map-wire" d={edge.d} />
                  <path className="station-map-wire-motion" d={edge.d} />
                  <path
                    className="station-map-hit"
                    d={edge.d}
                    onClick={() => selectEdge(edge.id)}
                  />
                  {Math.hypot(
                    edge.label.x - edge.anchor.x,
                    edge.label.y - edge.anchor.y,
                  ) > 11 && (
                    <path
                      className="station-map-leader"
                      d={`M ${edge.anchor.x} ${edge.anchor.y} L ${edge.label.x} ${edge.label.y}`}
                    />
                  )}
                </g>
              );
            })}
            {edges.map((edge) => {
              const { outbound, inbound, traffic, maxRttMs } = linkMetrics.get(
                edge.id,
              )!;
              const pendingTraffic =
                traffic === undefined &&
                stationLinkTrafficPending(history?.get(edge.id), now);
              const rate = (value?: number) =>
                value !== undefined
                  ? rateLabel(value, zh)
                  : pendingTraffic
                    ? sampling
                    : noSample;
              const rttText = maxRttMs === undefined ? noSample : rtt(maxRttMs);
              const [first, second] = edgeSites(edge);
              const readings = [
                {
                  direction: "outbound",
                  title: `↗ ${zh ? "出站" : "Out"}`,
                  text: rate(outbound),
                  y: -6,
                },
                {
                  direction: "inbound",
                  title: `↙ ${zh ? "入站" : "In"}`,
                  text: rate(inbound),
                  y: 15,
                },
              ];
              return (
                <g
                  className="station-map-link"
                  data-tone={edge.tone}
                  data-selected={edge.id === selected?.id}
                  key={edge.id}
                >
                  <g
                    transform={`translate(${edge.label.x} ${edge.label.y})`}
                    role="button"
                    tabIndex={0}
                    aria-pressed={edge.id === selected?.id}
                    aria-label={`${edgeLabel(edge)}, ${toneLabel(edge.tone)}, ${outboundLabel} ${first} → ${second} ${rate(outbound)}, ${inboundLabel} ${second} → ${first} ${rate(inbound)}, HTTP RTT ${rttText}, ${zh ? "丢包" : "Loss"} ${loss}`}
                    onClick={() => selectEdge(edge.id)}
                    onKeyDown={(event) => {
                      if (event.key === "Enter" || event.key === " ") {
                        event.preventDefault();
                        selectEdge(edge.id);
                      }
                    }}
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
                    <path
                      className="station-map-divider"
                      d="M 34 -21 v 42 M -99 0 H 102"
                    />
                    {readings.map(({ direction, title, text, y }) => (
                      <g key={direction} data-direction={direction}>
                        <text
                          className="station-map-direction-name"
                          x={-99}
                          y={y}
                        >
                          {title}
                        </text>
                        {pendingTraffic && !paused && (
                          <circle
                            className="station-map-sampling"
                            aria-hidden="true"
                            cx={-52}
                            cy={y - 4}
                            r={3.6}
                          />
                        )}
                        <text
                          textAnchor="end"
                          x={25}
                          y={y}
                          data-muted={text === noSample}
                        >
                          {text}
                        </text>
                      </g>
                    ))}
                    <text className="station-map-metric-label" x={42} y={-15}>
                      HTTP RTT
                    </text>
                    <text
                      textAnchor="end"
                      x={104}
                      y={-4}
                      data-muted={rttText === noSample}
                    >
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
              const choose = (trigger: SVGGElement) => {
                siteTrigger.current = trigger;
                setSelection({ kind: "site", id: card.id });
                if (!card.id.startsWith("site:")) revealInspector();
              };
              return (
                <g
                  className="station-map-card"
                  data-active={selectedSite?.id === card.id}
                  key={card.id}
                  transform={`translate(${card.x} ${card.y})`}
                  role="button"
                  tabIndex={0}
                  aria-label={name}
                  aria-pressed={selectedSite?.id === card.id}
                  onClick={(event) => choose(event.currentTarget)}
                  onKeyDown={(event) => {
                    if (event.key === "Enter" || event.key === " ") {
                      event.preventDefault();
                      choose(event.currentTarget);
                    }
                  }}
                >
                  <title>{name}</title>
                  <rect
                    className="station-map-device"
                    width={stationCard.width}
                    height={stationCard.height}
                    rx={8}
                  />
                  <rect
                    className="station-map-device-icon"
                    x={14}
                    y={14}
                    width={30}
                    height={30}
                    rx={5}
                  />
                  <Server x={21} y={21} size={16} aria-hidden="true" />
                  <text className="station-map-device-name" x={53} y={33}>
                    {fitLabel(name, 136, 14)}
                  </text>
                  <line
                    x1={14}
                    x2={186}
                    y1={54}
                    y2={54}
                    className="station-map-divider"
                  />
                  <rect
                    className="station-map-port"
                    x={14}
                    y={69}
                    width={6}
                    height={6}
                    rx={1}
                  />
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
        <aside
          ref={inspector}
          tabIndex={-1}
          className="station-map-inspector"
          aria-label={zh ? "拓扑详情" : "Topology details"}
        >
          {selectedPath && selected ? (
            <section className="station-map-selected">
              <header className="station-rail-header">
                <h3>{zh ? "链路详情" : "Link details"}</h3>
                <button
                  type="button"
                  aria-label={zh ? "收起站点网络" : "Collapse site network"}
                  onClick={closeSite}
                >
                  <X size={15} aria-hidden="true" />
                </button>
              </header>
              <div className="station-rail-endpoints">
                {edgeSites(selected).map((name, index) => (
                  <strong key={index}>{name}</strong>
                ))}
              </div>
              <div
                className="station-rail-directions"
                aria-label={zh ? "站间流量" : "Inter-site traffic"}
              >
                {(
                  [
                    [outboundLabel, "outbound"],
                    [inboundLabel, "inbound"],
                  ] as const
                ).map(([label, direction]) => {
                  const value = linkMetrics.get(selected.id)?.[direction];
                  return (
                    <div data-direction={direction} key={direction}>
                      <span>{label}</span>
                      <strong>
                        {value === undefined ? noSample : rateLabel(value, zh)}
                      </strong>
                    </div>
                  );
                })}
              </div>
              <label className="station-map-direction">
                {zh ? "节点上报方向" : "Reported node direction"}
                <select
                  value={keyOf(selectedPath)}
                  onChange={(event) => setPathKey(event.target.value)}
                >
                  {selected.paths.map((path) => (
                    <option
                      title={`${path.source} → ${path.destination}`}
                      key={keyOf(path)}
                      value={keyOf(path)}
                    >
                      {path.sourceNode} → {path.destination.split("/").at(-1)}
                    </option>
                  ))}
                </select>
              </label>
              <dl className="station-rail-readings">
                <div>
                  <dt>HTTP RTT</dt>
                  <dd>
                    {rtt(
                      !selectedPath.stale &&
                        selectedPath.responseUs !== undefined
                        ? selectedPath.responseUs / 1000
                        : undefined,
                    )}
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "探测状态" : "Probe status"}</dt>
                  <dd data-tone={stationMapTone(selectedPath)}>
                    {stationMapTone(selectedPath) === "down"
                      ? zh
                        ? "探测失败"
                        : "Probe failed"
                      : toneLabel(stationMapTone(selectedPath))}
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "上传速率" : "Upload rate"}</dt>
                  <dd>{rateLabel(selectedRates?.upload, zh)}</dd>
                </div>
                <div>
                  <dt>{zh ? "下载速率" : "Download rate"}</dt>
                  <dd>{rateLabel(selectedRates?.download, zh)}</dd>
                </div>
                <div>
                  <dt>{zh ? "丢包率" : "Packet loss"}</dt>
                  <dd>{loss}</dd>
                </div>
                <div>
                  <dt>{zh ? "上报时间" : "Reported"}</dt>
                  <dd>
                    {new Date(selectedPath.observedAt).toLocaleTimeString(
                      zh ? "zh-CN" : "en",
                    )}
                  </dd>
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
                onClick={() =>
                  inspect({
                    source: selectedPath.source,
                    target: selectedPath.destination,
                  })
                }
              >
                {zh ? "查看节点路径" : "Inspect node path"}
                <ArrowRight size={14} />
              </button>
            </section>
          ) : selectedSite ? (
            <section className="station-map-selected">
              <header className="station-rail-header">
                <h3>{siteLabel(selectedSite.id)}</h3>
                <button
                  type="button"
                  aria-label={zh ? "收起站点网络" : "Collapse site network"}
                  onClick={() => {
                    setSelection(undefined);
                    requestAnimationFrame(() => siteTrigger.current?.focus());
                  }}
                >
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
                    <h3>
                      {attention.length
                        ? zh
                          ? "待关注链路"
                          : "Links with issues"
                        : zh
                          ? "站间链路"
                          : "Inter-site links"}
                    </h3>
                    <small>{zh ? "最高 RTT" : "Max RTT"}</small>
                  </header>
                  {observedLinks.map(({ edge, maxRttMs }) => (
                    <button
                      key={edge.id}
                      type="button"
                      className="station-rail-link"
                      data-tone={edge.tone}
                      aria-label={edgeLabel(edge)}
                      onClick={() => selectEdge(edge.id)}
                    >
                      <span className="station-rail-endpoints">
                        <span>{siteLabel(edge.from)}</span>
                        <span>{siteLabel(edge.to)}</span>
                      </span>
                      <span className="station-rail-signal">
                        <strong>{rtt(maxRttMs)}</strong>
                        <small>{toneLabel(edge.tone)}</small>
                      </span>
                    </button>
                  ))}
                  {edges.length > observedLinks.length && (
                    <button
                      type="button"
                      className="station-rail-all"
                      onClick={() => {
                        setExpanded(true);
                        document.getElementById(`${id}-link-stats`)?.focus();
                      }}
                    >
                      {zh
                        ? `查看全部 ${edges.length} 条链路`
                        : `View all ${edges.length} links`}
                      <ArrowDown size={14} />
                    </button>
                  )}
                </section>
              ) : (
                <div className="station-rail-empty">
                  <p>
                    {alerts
                      ? zh
                        ? "没有异常链路"
                        : "No links with issues"
                      : zh
                        ? "暂无站间链路上报"
                        : "No inter-site link reports yet"}
                  </p>
                </div>
              )}
            </>
          )}
        </aside>
      </div>
      <footer className="station-map-caption">
        {zh
          ? "出站从左侧站点发出，入站流回左侧站点。纵向链路以上方站点为准。Station 未采集丢包率。"
          : "Outbound starts at the site on the left (or above for vertical links). Inbound flows back to that site. Station does not measure packet loss."}
      </footer>
      {openSite !== undefined && (
        <StationSiteNetwork
          key={openSite}
          site={openSite}
          headingID={siteNetworkID}
          inventory={members}
          scope={inventory}
          paths={stationPaths}
          labels={labels}
          zh={zh}
          back={closeSite}
          inspect={inspect}
          formatRate={rateLabel}
          formatRtt={rtt}
        />
      )}
      <div className="station-link-analysis">
        {openSite === undefined && (
          <StationLinkTrends
            links={chartRows.map(({ edge }) => ({
              id: edge.id,
              label: edgeLabel(edge),
              sites: edgeSites(edge),
              reverse: reversedEdges.has(edge.id),
              tone: edge.tone,
            }))}
            selected={selected?.id}
            onSelect={(id) => selectEdge(id, false)}
            history={history}
            now={now}
            zh={zh}
            formatRate={(value) => rateLabel(value, zh)}
            formatRtt={rtt}
          >
            {selected && (
              <StationLinkDistribution
                id={distributionID}
                groups={distribution}
                labelSite={siteLabel}
                zh={zh}
                formatRate={rateLabel}
              />
            )}
          </StationLinkTrends>
        )}
        {chartRows.length > 0 && (
          <section
            className="station-link-stats"
            aria-labelledby={`${id}-link-stats`}
          >
            <h3 id={`${id}-link-stats`} tabIndex={-1}>
              {zh ? "站间链路统计" : "Inter-site link statistics"}
            </h3>
            <table role="table" aria-labelledby={`${id}-link-stats`}>
              <thead role="rowgroup">
                <tr role="row">
                  <th scope="col">{zh ? "站点链路" : "Site link"}</th>
                  <th scope="col">{outboundLabel}</th>
                  <th scope="col">{inboundLabel}</th>
                  <th scope="col">
                    {zh ? "最高 HTTP RTT" : "Highest HTTP RTT"}
                  </th>
                </tr>
              </thead>
              <tbody role="rowgroup">
                {visibleStats.map(({ edge, outbound, inbound, maxRttMs }) => (
                  <tr
                    role="row"
                    key={edge.id}
                    data-selected={edge.id === selected?.id}
                  >
                    <th scope="row">
                      <button
                        type="button"
                        data-tone={edge.tone}
                        aria-label={edgeLabel(edge)}
                        onClick={() => {
                          selectEdge(edge.id);
                          requestAnimationFrame(() =>
                            inspector.current?.focus(),
                          );
                        }}
                      >
                        <i aria-hidden="true" />
                        <span>
                          {edgeSites(edge)[0]}
                          <small>{edgeSites(edge)[1]}</small>
                        </span>
                      </button>
                    </th>
                    {(
                      [
                        [outboundLabel, outbound, "outbound"],
                        [inboundLabel, inbound, "inbound"],
                      ] as const
                    ).map(([title, value, direction]) => (
                      <td
                        role="cell"
                        key={direction}
                        data-direction={direction}
                      >
                        <span
                          className="station-stat-mobile-label"
                          aria-hidden="true"
                        >
                          {title}
                        </span>
                        <LinkMetricBar
                          value={value}
                          max={maxTraffic}
                          text={rateLabel(value, zh)}
                          zh={zh}
                        />
                      </td>
                    ))}
                    <td role="cell">
                      <span
                        className="station-stat-mobile-label"
                        aria-hidden="true"
                      >
                        {zh ? "最高 HTTP RTT" : "Highest HTTP RTT"}
                      </span>
                      <LinkMetricBar
                        value={maxRttMs}
                        max={maxRtt}
                        text={rtt(maxRttMs)}
                        zh={zh}
                      />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
            {chartRows.length > 6 && (
              <button
                type="button"
                className="station-stat-toggle"
                aria-expanded={expanded}
                onClick={() => setExpanded(!expanded)}
              >
                {expanded
                  ? zh
                    ? "收起链路"
                    : "Show fewer links"
                  : zh
                    ? `展开全部 ${chartRows.length} 条`
                    : `Show all ${chartRows.length} links`}
              </button>
            )}
          </section>
        )}
      </div>
    </div>
  );
}

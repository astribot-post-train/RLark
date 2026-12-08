import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
} from "react";
import {
  ArrowLeft,
  Crosshair,
  Maximize,
  Minus,
  Plus,
  Radio,
  Scan,
  Server,
} from "lucide-react";
import type {
  stationClusterLabels,
  StationMember,
} from "../../lib/stationOverview";
import type { StationTelemetryPath } from "../../lib/stationTelemetry";
import { fitLabel } from "./model";
import {
  buildStationMap,
  stationCard,
  stationMapTone,
  stationSiteKey,
  type StationMapFilter,
  type StationMapTone,
} from "./stationMap";
import "./station-map.css";

const filters = [
  ["all", "全部", "All links"],
  ["same", "同站", "Same site"],
  ["cross", "跨站", "Cross-site"],
  ["alerts", "异常", "Attention"],
] as const;
const status = {
  good: ["可达", "Reachable"],
  down: ["建连失败", "Connection failed"],
  stale: ["上报过期", "Stale report"],
  unknown: ["仅计数", "Counters only"],
} as const;

// A small node map would otherwise be magnified to the full panel width,
// inflating cards, labels and type along with it.
const maxMapScale = 1.2;
const maxTextScale = 1.2;
// Below this automatic fit, cards and captions get too small to read; the
// canvas scrolls instead, as it already did before the fit was capped.
const minFitScale = 0.85;

function toneLabel(tone: StationMapTone, zh: boolean) {
  return status[tone][zh ? 0 : 1];
}

function byteLabel(value: number | undefined, zh: boolean) {
  if (value == null) return "—";
  const unit =
    value >= 1024 ** 3
      ? (["GiB", 1024 ** 3] as const)
      : value >= 1024 ** 2
        ? (["MiB", 1024 ** 2] as const)
        : value >= 1024
          ? (["KiB", 1024] as const)
          : (["B", 1] as const);
  return `${(value / unit[1]).toLocaleString(zh ? "zh-CN" : "en", { maximumFractionDigits: 1 })} ${unit[0]}`;
}

export function StationMap({
  paths,
  inventory,
  labels,
  zh,
  paused,
}: {
  paths: StationTelemetryPath[];
  inventory: StationMember[];
  labels: ReturnType<typeof stationClusterLabels>;
  zh: boolean;
  paused: boolean;
}) {
  const id = useId();
  const mapRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLDivElement>(null);
  const [canvasWidth, setCanvasWidth] = useState(0);
  const [filter, setFilter] = useState<StationMapFilter>("all");
  const [focus, setFocus] = useState("");
  const [site, setSite] = useState("");
  const [edgeId, setEdgeId] = useState("");
  const [pathKey, setPathKey] = useState("");
  const [zoom, setZoom] = useState(100);
  const members = useMemo(
    () =>
      [
        ...new Set(
          paths
            .filter((path) => !site || stationSiteKey(path) === site)
            .map((path) => path.source),
        ),
      ].sort(),
    [paths, site],
  );
  const activeFocus = members.includes(focus) ? focus : "";
  const scene = useMemo(
    () => buildStationMap(paths, activeFocus, filter, inventory),
    [paths, activeFocus, filter, inventory],
  );
  const selected = scene.edges.find((edge) => edge.id === edgeId);
  const selectedPaths = selected?.paths ?? [];
  const keyOf = (path: StationTelemetryPath) =>
    JSON.stringify([path.source, path.destination]);
  const selectedPath =
    selectedPaths.find((path) => keyOf(path) === pathKey) ?? selectedPaths[0];
  const activeRows = paths.filter((path) => !path.stale);
  const freshStations = new Set(activeRows.map((path) => path.source)).size;
  const staleStations = new Set(
    paths.filter((path) => path.stale).map((path) => path.source),
  ).size;
  const selectEdge = (edge: string) => {
    setEdgeId(edge);
    setPathKey("");
  };

  const drillDown = (card: (typeof scene.cards)[number]) => {
    if (activeFocus && !paths.some((path) => path.source === card.id)) return;
    const candidates = activeFocus
      ? [card.id]
      : card.members.filter((member) =>
          paths.some((path) => path.source === member),
        );
    if (!candidates.length) return;
    const counts = new Map<string, number>();
    for (const path of paths)
      counts.set(path.source, (counts.get(path.source) ?? 0) + 1);
    const next = [...candidates].sort(
      (a, b) =>
        (counts.get(b) ?? 0) - (counts.get(a) ?? 0) || a.localeCompare(b),
    )[0];
    const row = paths.find((path) => path.source === next)!;
    setSite(stationSiteKey(row));
    setFocus(next);
    setEdgeId("");
    setZoom(100);
  };

  const siteLabel = (key: string) =>
    key.startsWith("site:")
      ? labels.site(key.slice(5))
      : key.startsWith("cluster:")
        ? labels.cluster(key.slice(8))
        : key;
  const fullScreen = () => {
    if (document.fullscreenElement === mapRef.current)
      void document.exitFullscreen().catch(() => {});
    else void mapRef.current?.requestFullscreen?.().catch(() => {});
  };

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
    ? Math.min(maxMapScale, Math.max(minFitScale, canvasWidth / scene.width))
    : 1;
  const renderScale = fitScale * (zoom / 100);
  // Past the ceiling, keep type at its screen size instead of magnifying it
  // with the canvas; zoomed-out views shrink type with the canvas.
  const textScale = Math.min(1, maxTextScale / renderScale);
  return (
    <div
      className="station-map"
      ref={mapRef}
      style={{ "--station-map-ui-scale": textScale } as CSSProperties}
      data-view={activeFocus ? "node" : "sites"}
      data-paused={paused}
    >
      <div className="station-map-toolbar">
        <div
          role="group"
          aria-label={zh ? "链路筛选" : "Filter links"}
          className="station-map-filters"
        >
          {filters.map(([value, cn, en]) => (
            <button
              key={value}
              type="button"
              aria-pressed={filter === value}
              onClick={() => {
                setFilter(value);
                setEdgeId("");
              }}
            >
              {zh ? cn : en}
            </button>
          ))}
        </div>
        <div className="station-map-tools">
          {activeFocus && (
            <>
              <button
                type="button"
                onClick={() => {
                  setFocus("");
                  setSite("");
                  setEdgeId("");
                  setZoom(100);
                }}
              >
                <ArrowLeft size={15} />
                {zh ? "站点总览" : "Site overview"}
              </button>
              <select
                aria-label={zh ? "选择 Station 节点" : "Select Station node"}
                value={activeFocus}
                onChange={(event) => {
                  setFocus(event.target.value);
                  setEdgeId("");
                }}
              >
                {members.map((member) => (
                  <option key={member} value={member}>
                    {member.split("/").at(-1)}
                  </option>
                ))}
              </select>
            </>
          )}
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
      <div className="station-map-body">
        <div
          className="station-map-canvas"
          ref={canvasRef}
          tabIndex={0}
          aria-label={
            zh
              ? "Station 拓扑画布，可滚动"
              : "Scrollable Station topology canvas"
          }
        >
          <svg
            style={{
              width: `${(scene.width * renderScale).toFixed(1)}px`,
              aspectRatio: `${scene.width} / ${scene.height}`,
            }}
            viewBox={`0 0 ${scene.width} ${scene.height}`}
            aria-label={zh ? "Station 分层连接图" : "Station connection map"}
          >
            <defs>
              <pattern
                id={`${id}-grid`}
                width="16"
                height="16"
                patternUnits="userSpaceOnUse"
              >
                <circle cx="1" cy="1" r="1" className="station-map-dot" />
              </pattern>
            </defs>
            <rect
              width={scene.width}
              height={scene.height}
              fill={`url(#${id}-grid)`}
            />
            {scene.edges.map((edge) => {
              const active = edge.id === edgeId;
              const moving =
                !paused &&
                edge.paths.some(
                  (path) =>
                    path.wireguardPeer &&
                    !path.stale &&
                    Boolean(path.sampleSeconds) &&
                    ((path.sentDelta ?? 0) > 0 ||
                      (path.receivedDelta ?? 0) > 0),
                );
              return (
                <g
                  className="station-map-connection"
                  data-tone={edge.tone}
                  data-selected={active}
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
            {scene.edges.map((edge) => {
              const active = edge.id === edgeId;
              const title = `${siteLabel(edge.from)} ↔ ${edge.to === "peer" ? (zh ? "未解析对端" : "Unresolved peers") : siteLabel(edge.to)}`;
              const rtts = edge.paths.flatMap((path) =>
                !path.stale && path.connected && path.responseUs !== undefined
                  ? [path.responseUs]
                  : [],
              );
              const maxRtt = rtts.length
                ? Number((Math.max(...rtts) / 1000).toFixed(2))
                : undefined;
              return (
                <g
                  className="station-map-link"
                  data-tone={edge.tone}
                  data-selected={active}
                  key={edge.id}
                >
                  <title>{title}</title>
                  <g
                    transform={`translate(${edge.label.x} ${edge.label.y}) scale(${textScale})`}
                    role="button"
                    tabIndex={0}
                    aria-pressed={active}
                    aria-label={title}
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
                      x={-56}
                      y={-12}
                      width={112}
                      height={24}
                      rx={5}
                    />
                    <circle
                      className="station-map-link-indicator"
                      cx={-44}
                      cy={0}
                      r={3}
                    />
                    <text x={-34} y={4}>
                      {maxRtt === undefined
                        ? `${edge.paths.length} ${zh ? "条观测" : "reports"}`
                        : `${zh ? "最高" : "Max"} ${maxRtt} ms`}
                    </text>
                  </g>
                </g>
              );
            })}
            {scene.cards.map((card) => {
              const name = card.label
                ? activeFocus
                  ? card.label
                  : siteLabel(card.id)
                : zh
                  ? "未解析对端"
                  : "Unresolved peers";
              const canDrill = card.members.some((member) =>
                paths.some((path) => path.source === member),
              );
              return (
                <g
                  className="station-map-card"
                  data-active={activeFocus === card.id}
                  key={card.id}
                  transform={`translate(${card.x} ${card.y})`}
                  role={canDrill ? "button" : undefined}
                  tabIndex={canDrill ? 0 : undefined}
                  aria-label={name}
                  onClick={() => drillDown(card)}
                  onKeyDown={(event) => {
                    if (
                      canDrill &&
                      (event.key === "Enter" || event.key === " ")
                    ) {
                      event.preventDefault();
                      drillDown(card);
                    }
                  }}
                >
                  <title>{name}</title>
                  <rect
                    className="station-map-device"
                    width={stationCard.width}
                    height={stationCard.height}
                    rx={9}
                  />
                  <rect
                    className="station-map-device-icon"
                    x={14}
                    y={14}
                    width={30}
                    height={30}
                    rx={6}
                  />
                  <Server x={21} y={21} size={16} aria-hidden="true" />
                  <text className="station-map-device-name" x={54} y={33}>
                    {fitLabel(name, 132, 14)}
                  </text>
                  <line
                    x1={14}
                    x2={186}
                    y1={54}
                    y2={54}
                    className="station-map-divider"
                  />
                  {Array.from({ length: 4 }, (_, index) => (
                    <rect
                      key={index}
                      className="station-map-port"
                      x={14 + index * 8}
                      y={70}
                      width={4}
                      height={5}
                      rx={1}
                    />
                  ))}
                  <text className="station-map-device-meta" x={51} y={76}>
                    {card.cluster
                      ? fitLabel(labels.cluster(card.cluster), 135, 11)
                      : `${card.members.length} ${zh ? "节点" : "nodes"}${card.localPaths ? ` · ${card.localPaths} ${zh ? "同站观测" : "local reports"}` : ""}`}
                  </text>
                </g>
              );
            })}
          </svg>
        </div>
        <aside
          className="station-map-inspector"
          data-selected={!!selectedPath}
          aria-label={zh ? "链路详情" : "Link details"}
        >
          <div className="station-map-inspector-title">
            <Crosshair size={15} />
            <strong>{zh ? "链路详情" : "Link details"}</strong>
          </div>
          {selectedPath ? (
            <>
              {selectedPaths.length > 1 && (
                <select
                  aria-label={zh ? "选择方向" : "Choose direction"}
                  value={keyOf(selectedPath)}
                  onChange={(event) => setPathKey(event.target.value)}
                >
                  {selectedPaths.map((path) => (
                    <option key={keyOf(path)} value={keyOf(path)}>
                      {path.source.split("/").at(-1)} →{" "}
                      {path.destination.split("/").at(-1)}
                    </option>
                  ))}
                </select>
              )}
              <div className="station-map-endpoints">
                <span>{selectedPath.source}</span>
                <span aria-hidden="true">↓</span>
                <span>{selectedPath.destination}</span>
              </div>
              <dl>
                <div>
                  <dt>{zh ? "探测" : "Probe"}</dt>
                  <dd data-tone={stationMapTone(selectedPath)}>
                    {toneLabel(stationMapTone(selectedPath), zh)}
                  </dd>
                </div>
                <div>
                  <dt>HTTP RTT</dt>
                  <dd>
                    {selectedPath.responseUs == null
                      ? "—"
                      : `${(selectedPath.responseUs / 1000).toLocaleString(zh ? "zh-CN" : "en", { maximumFractionDigits: 3 })} ms`}
                  </dd>
                </div>
                <div>
                  <dt>{zh ? "上传增量" : "Upload change"}</dt>
                  <dd>{byteLabel(selectedPath.sentDelta, zh)}</dd>
                </div>
                <div>
                  <dt>{zh ? "下载增量" : "Download change"}</dt>
                  <dd>{byteLabel(selectedPath.receivedDelta, zh)}</dd>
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
            </>
          ) : (
            <>
              <p>
                {zh
                  ? "点击连线查看方向、延迟与传输量。点击站点下钻至节点。"
                  : "Select a link to inspect direction, latency and traffic. Select a site to open its nodes."}
              </p>
              <div className="station-map-fresh">
                <Radio size={15} />
                <span>{zh ? "有新鲜上报" : "Reporting"}</span>
                <strong>{freshStations}</strong>
              </div>
              <div className="station-map-fresh">
                <Radio size={15} />
                <span>{zh ? "上报过期" : "Stale reports"}</span>
                <strong>{staleStations}</strong>
              </div>
            </>
          )}
          <div className="station-map-legend">
            {(["good", "down", "stale", "unknown"] as const).map((tone) => (
              <span key={tone} data-tone={tone}>
                <i />
                {toneLabel(tone, zh)}
              </span>
            ))}
          </div>
        </aside>
      </div>
    </div>
  );
}

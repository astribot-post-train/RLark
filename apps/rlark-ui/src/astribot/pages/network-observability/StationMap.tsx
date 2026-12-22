import { useEffect, useId, useMemo, useRef, useState, type CSSProperties } from "react";
import { Maximize, Minus, Plus, Scan } from "lucide-react";
import type { stationClusterLabels, StationMember } from "../../lib/stationOverview";
import type { StationTelemetryPath } from "../../lib/stationTelemetry";
import {
  buildStationMap,
  formatByteRate,
  stationDisplayDirection,
  stationLinkDistribution,
  stationLinkMetrics,
  stationLinkNeedsAttention,
  stationLinkPriority,
  stationLinkStatuses,
  type StationLinkHistory,
  type StationMapEdge,
} from "./stationMap";
import { StationLinkTrends } from "./StationLinkCharts";
import { StationLinkDistribution } from "./StationLinkDistribution";
import { StationLinkStatsTable } from "./StationLinkStatsTable";
import { StationMapCanvas } from "./StationMapCanvas";
import { StationMapInspector } from "./StationMapInspector";
import { StationSiteNetwork } from "./StationSiteNetwork";
import "./station-map.css";
import "./station-map-canvas.css";
import "./station-map-inspector.css";
import "./station-link-stats.css";
import "./station-link-charts.css";
import "./station-link-distribution.css";

export type StationNodeSelection = {
  source?: string;
  reverse?: boolean;
  target?: string;
  site?: string;
};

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
  const inspector = useRef<HTMLElement>(null);
  const [canvasWidth, setCanvasWidth] = useState(0);
  const [alerts, setAlerts] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [selection, setSelection] = useState<{ kind: "link" | "site"; id: string }>();
  const [pathKey, setPathKey] = useState("");
  const [zoom, setZoom] = useState(100);

  const scene = useMemo(() => buildStationMap(paths, inventory), [paths, inventory]);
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

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const measure = () => setCanvasWidth(canvas.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(canvas);
    return () => observer.disconnect();
  }, []);

  const edges = alerts ? scene.edges.filter(({ tone }) => stationLinkNeedsAttention(tone)) : scene.edges;
  const selected = selection?.kind === "link" ? edges.find((edge) => edge.id === selection.id) : undefined;
  const selectedSite = selection?.kind === "site" ? scene.cards.find((card) => card.id === selection.id) : undefined;
  const keyOf = (path: StationTelemetryPath) => JSON.stringify([path.source, path.destination]);
  const selectedPath = selected?.paths.find((path) => keyOf(path) === pathKey) ?? selected?.paths[0];

  const revealInspector = () => {
    if (window.matchMedia("(max-width: 1100px)").matches) {
      requestAnimationFrame(() => inspector.current?.scrollIntoView({ block: "nearest" }));
    }
  };
  const selectEdge = (edge: string, reveal = true) => {
    setSelection({ kind: "link", id: edge });
    setPathKey("");
    if (reveal) revealInspector();
  };
  const selectSite = (cardID: string) => {
    setSelection({ kind: "site", id: cardID });
    if (!cardID.startsWith("site:")) revealInspector();
  };
  // Focus goes to what was open on the map: the list button that may have opened a link is gone by then.
  const closeDetails = () => {
    setSelection(undefined);
    requestAnimationFrame(() => document.getElementById(`${id}-${selection?.kind}-${selection?.id}`)?.focus());
  };

  const siteLabel = (key: string) =>
    key.startsWith("site:")
      ? labels.site(key.slice(5))
      : key.startsWith("cluster:")
        ? labels.cluster(key.slice(8))
        : zh ? "未解析对端" : "Unresolved peers";
  const edgeSites = (edge: StationMapEdge) =>
    (reversedEdges.has(edge.id) ? [edge.to, edge.from] : [edge.from, edge.to]).map(siteLabel);
  const edgeLabel = (edge: StationMapEdge) => edgeSites(edge).join(" ↔ ");
  const fmt = new Intl.NumberFormat(zh ? "zh-CN" : "en", { maximumFractionDigits: 2 });
  const rtt = (ms?: number) => (ms === undefined ? "—" : `${fmt.format(ms)} ms`);

  const distribution = selected ? stationLinkDistribution(selected, inventory) : [];
  if (selected && reversedEdges.has(selected.id)) distribution.reverse();
  const chartRows = edges
    .map((edge) => ({ edge, ...linkMetrics.get(edge.id)! }))
    .sort((a, b) => (b.maxRttMs ?? -1) - (a.maxRttMs ?? -1) || (b.traffic ?? -1) - (a.traffic ?? -1));
  const attention = chartRows.filter(({ edge }) => stationLinkNeedsAttention(edge.tone));
  const observedLinks = (attention.length ? attention : [...chartRows])
    .sort((a, b) => stationLinkPriority(a.edge.tone) - stationLinkPriority(b.edge.tone))
    .slice(0, 3);

  const fullScreen = () => {
    if (document.fullscreenElement === mapRef.current) void document.exitFullscreen().catch(() => {});
    else void mapRef.current?.requestFullscreen().catch(() => {});
  };
  const inspect = (target: StationNodeSelection) => {
    const open = () => onInspect(target);
    if (document.fullscreenElement === mapRef.current) void document.exitFullscreen().then(open, open);
    else open();
  };

  const fitScale = canvasWidth ? Math.min(1.2, Math.max(0.85, canvasWidth / scene.width)) : 1;
  const renderScale = (fitScale * zoom) / 100;
  const textScale = Math.min(1, 1.2 / renderScale);
  const openSite = selectedSite?.id.startsWith("site:") ? selectedSite.id.slice(5) : undefined;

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
          <button type="button" aria-pressed={alerts} onClick={() => setAlerts(!alerts)}>
            {zh ? "仅看异常" : "Show issues only"}
          </button>
        </div>
        <div className="station-map-tools">
          <div className="station-map-zoom" role="group" aria-label={zh ? "缩放" : "Zoom"}>
            <button type="button" aria-label={zh ? "缩小" : "Zoom out"} disabled={zoom <= 60} onClick={() => setZoom((n) => n - 20)}>
              <Minus size={15} />
            </button>
            <button type="button" aria-label={zh ? "恢复默认缩放" : "Reset zoom"} onClick={() => setZoom(100)}>
              <Maximize size={14} />
              {zoom}%
            </button>
            <button type="button" aria-label={zh ? "放大" : "Zoom in"} disabled={zoom >= 180} onClick={() => setZoom((n) => n + 20)}>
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
      <div className="station-map-legend" role="group" aria-label={zh ? "站间链路颜色图例" : "Inter-site link color legend"}>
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
        <StationMapCanvas
          id={id}
          canvasRef={canvasRef}
          scene={scene}
          edges={edges}
          linkMetrics={linkMetrics}
          history={history}
          now={now}
          paused={paused}
          zh={zh}
          renderScale={renderScale}
          selectedEdgeID={selected?.id}
          selectedSiteID={selectedSite?.id}
          siteLabel={siteLabel}
          edgeSites={edgeSites}
          edgeLabel={edgeLabel}
          rtt={rtt}
          onSelectEdge={selectEdge}
          onSelectSite={selectSite}
        />
        <StationMapInspector
          id={id}
          inspectorRef={inspector}
          distributionID={distributionID}
          siteNetworkID={siteNetworkID}
          zh={zh}
          alerts={alerts}
          edges={edges}
          observedLinks={observedLinks}
          hasAttention={attention.length > 0}
          selected={selected}
          selectedPath={selectedPath}
          selectedSite={selectedSite}
          openSite={openSite}
          linkMetrics={linkMetrics}
          keyOf={keyOf}
          siteLabel={siteLabel}
          edgeSites={edgeSites}
          edgeLabel={edgeLabel}
          rtt={rtt}
          onPathKey={setPathKey}
          onSelectEdge={selectEdge}
          onClose={closeDetails}
          onExpandAll={() => setExpanded(true)}
          onInspect={inspect}
        />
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
          back={closeDetails}
          inspect={inspect}
          formatRate={formatByteRate}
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
            onSelect={(edgeID) => selectEdge(edgeID, false)}
            history={history}
            now={now}
            zh={zh}
            formatRate={(value) => formatByteRate(value, zh)}
            formatRtt={rtt}
          >
            {selected && (
              <StationLinkDistribution
                id={distributionID}
                groups={distribution}
                labelSite={siteLabel}
                zh={zh}
                formatRate={formatByteRate}
              />
            )}
          </StationLinkTrends>
        )}
        <StationLinkStatsTable
          id={id}
          rows={chartRows}
          expanded={expanded}
          selectedEdgeID={selected?.id}
          zh={zh}
          edgeSites={edgeSites}
          edgeLabel={edgeLabel}
          rtt={rtt}
          onSelectEdge={(edgeID) => {
            selectEdge(edgeID);
            requestAnimationFrame(() => inspector.current?.focus());
          }}
          onToggleExpand={() => setExpanded(!expanded)}
        />
      </div>
    </div>
  );
}

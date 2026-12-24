import { useEffect, useId, useMemo, useRef, useState, type CSSProperties } from "react";
import { bilingual } from "../../i18n";
import type { stationClusterLabels, StationMember } from "../../lib/stationOverview";
import type { StationTelemetryPath } from "../../lib/stationTelemetry";
import type { StationLinkHistory } from "./linkHistory";
import { stationLinkNeedsAttention, stationLinkPriority } from "./linkMetrics";
import {
  buildStationMap,
  rankStationLinks,
  stationLinkRows,
  type StationLinkRow,
  type StationNodeSelection,
} from "./stationMap";
import { StationLinkTrends } from "./StationLinkCharts";
import { StationLinkDistribution } from "./StationLinkDistribution";
import { StationLinkStatsTable } from "./StationLinkStatsTable";
import { StationMapCanvas } from "./StationMapCanvas";
import { StationMapInspector } from "./StationMapInspector";
import { StationMapLegend, StationMapToolbar } from "./StationMapToolbar";
import { StationSiteNetwork } from "./StationSiteNetwork";
import "./station-map.css";
import "./station-map-canvas.css";
import "./station-map-inspector.css";
import "./station-link-stats.css";
import "./station-link-charts.css";
import "./station-link-distribution.css";

// path is the node pair chosen on a link; without one the first pair is shown.
type Selection = { kind: "link" | "site"; id: string; path?: string };

/** The zoom chosen over the scale that fits the drawing to its frame, and what keeps its text from growing with it. */
function useMapScale(sceneWidth: number) {
  const canvasRef = useRef<HTMLDivElement>(null);
  const [canvasWidth, setCanvasWidth] = useState(0);
  const [zoom, setZoom] = useState(100);
  useEffect(() => {
    const element = canvasRef.current!;
    const measure = () => setCanvasWidth(element.clientWidth);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  const fitScale = canvasWidth ? Math.min(1.2, Math.max(0.85, canvasWidth / sceneWidth)) : 1;
  const renderScale = (fitScale * zoom) / 100;
  return { canvasRef, zoom, setZoom, renderScale, textScale: Math.min(1, 1.2 / renderScale) };
}

/** The links the overview lists: the worst of those with issues, or of all when none has any. */
function linksToWatch(ranked: StationLinkRow[]) {
  const attention = ranked.filter(({ edge }) => stationLinkNeedsAttention(edge.tone));
  const observed = (attention.length ? attention : [...ranked])
    .sort((a, b) => stationLinkPriority(a.edge.tone) - stationLinkPriority(b.edge.tone))
    .slice(0, 3);
  return { observed, hasAttention: attention.length > 0 };
}

/** What is open on the map, and moving the view and the focus with it. */
function useMapSelection(id: string) {
  const inspectorRef = useRef<HTMLElement>(null);
  const [selection, setSelection] = useState<Selection>();
  // On a narrow page the inspector is under the map, out of sight.
  const revealInspector = () => {
    if (window.matchMedia("(max-width: 1100px)").matches) {
      requestAnimationFrame(() => inspectorRef.current?.scrollIntoView({ block: "nearest" }));
    }
  };
  const showLink = (linkID: string) => setSelection({ kind: "link", id: linkID });
  const selectLink = (linkID: string) => {
    showLink(linkID);
    revealInspector();
  };
  const inspectLink = (linkID: string) => {
    selectLink(linkID);
    requestAnimationFrame(() => inspectorRef.current?.focus());
  };
  const selectSite = (site: string) => setSelection({ kind: "site", id: site });
  const selectPath = (path: string) => setSelection({ ...selection!, path });
  // Focus goes to what was open on the map: the list button that may have opened a link is gone by then.
  const close = () => {
    setSelection(undefined);
    requestAnimationFrame(() => document.getElementById(`${id}-${selection?.kind}-${selection?.id}`)?.focus());
  };
  return { inspectorRef, selection, showLink, selectLink, inspectLink, selectSite, selectPath, close };
}

function useStationLinks(
  paths: StationTelemetryPath[],
  inventory: StationMember[],
  siteLabel: (site: string) => string,
  alerts: boolean,
) {
  const scene = useMemo(() => buildStationMap(paths, inventory), [paths, inventory]);
  const all = useMemo(() => stationLinkRows(scene, siteLabel), [scene, siteLabel]);
  const links = alerts ? all.filter(({ edge }) => stationLinkNeedsAttention(edge.tone)) : all;
  return { scene, links, ranked: rankStationLinks(links) };
}

type Props = {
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
};

export function StationMap({
  paths, stationPaths, members, history, now, inventory, labels, zh, paused, onInspect,
}: Props) {
  const id = useId();
  const distributionID = `${id}-node-distribution`;
  const siteNetworkID = `${id}-site-network`;
  const mapRef = useRef<HTMLDivElement>(null);
  const { inspectorRef, selection, close, ...pick } = useMapSelection(id);
  const [alerts, setAlerts] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const { scene, links, ranked } = useStationLinks(paths, inventory, labels.site, alerts);
  const { canvasRef, zoom, setZoom, renderScale, textScale } = useMapScale(scene.width);
  const selected = selection?.kind === "link" ? links.find(({ edge }) => edge.id === selection.id) : undefined;
  const selectedSite = selection?.kind === "site" ? scene.cards.find((card) => card.id === selection.id) : undefined;

  const inspect = (target: StationNodeSelection) => {
    const open = () => onInspect(target);
    if (document.fullscreenElement === mapRef.current) void document.exitFullscreen().then(open, open);
    else open();
  };

  return (
    <div
      className="station-map"
      ref={mapRef}
      data-paused={paused}
      style={{ "--station-map-ui-scale": textScale } as CSSProperties}
    >
      <StationMapToolbar
        mapRef={mapRef} zh={zh} siteCount={scene.cards.length} linkCount={links.length}
        alerts={alerts} onAlerts={setAlerts} zoom={zoom} onZoom={setZoom}
      />
      <StationMapLegend zh={zh} />
      <div className="station-map-body">
        <StationMapCanvas
          id={id} canvasRef={canvasRef} zh={zh} paused={paused} renderScale={renderScale}
          scene={scene} links={links} history={history} now={now} siteLabel={labels.site}
          selectedLinkID={selected?.edge.id} selectedSiteID={selectedSite?.id}
          onSelectLink={pick.selectLink} onSelectSite={pick.selectSite}
        />
        <StationMapInspector
          id={id} inspectorRef={inspectorRef} zh={zh}
          distributionID={distributionID} siteNetworkID={siteNetworkID}
          alerts={alerts} links={links} {...linksToWatch(ranked)} siteLabel={labels.site}
          selected={selected} selectedSite={selectedSite} pathKey={selection?.path}
          onPathKey={pick.selectPath}
          onSelectLink={pick.selectLink} onClose={close} onInspect={inspect}
          onExpandAll={() => setExpanded(true)}
        />
      </div>
      <footer className="station-map-caption">
        {bilingual(zh)(
          "出站从左侧站点发出，入站流回左侧站点。纵向链路以上方站点为准。Station 未采集丢包率。",
          "Outbound starts at the site on the left (or above for vertical links). Inbound flows back to that site. Station does not measure packet loss.",
        )}
      </footer>
      {selectedSite && (
        <StationSiteNetwork
          key={selectedSite.id} site={selectedSite.id} headingID={siteNetworkID}
          inventory={members} scope={inventory} paths={stationPaths} labels={labels} zh={zh}
          back={close} inspect={inspect}
        />
      )}
      <div className="station-link-analysis">
        {!selectedSite && (
          <StationLinkTrends
            links={ranked} selected={selected?.edge.id} history={history} now={now} zh={zh}
            onSelect={pick.showLink}
          >
            {selected && (
              <StationLinkDistribution
                id={distributionID} link={selected} inventory={inventory}
                labelSite={labels.site} zh={zh}
              />
            )}
          </StationLinkTrends>
        )}
        <StationLinkStatsTable
          id={id} links={ranked} selectedLinkID={selected?.edge.id} zh={zh}
          expanded={expanded} onToggleExpand={() => setExpanded(!expanded)}
          onSelectLink={pick.inspectLink}
        />
      </div>
    </div>
  );
}

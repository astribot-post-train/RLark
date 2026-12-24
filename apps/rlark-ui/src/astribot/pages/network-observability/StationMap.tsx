import { useId, useMemo, useRef, useState, type CSSProperties } from "react";
import { bilingual } from "../../i18n";
import type { stationClusterLabels, StationMember } from "../../lib/stationOverview";
import type { StationTelemetryPath } from "../../lib/stationTelemetry";
import type { StationLinkHistory } from "./linkHistory";
import { stationLinkNeedsAttention } from "./linkMetrics";
import {
  buildStationMap,
  rankStationLinks,
  stationLinkRows,
  type StationNodeSelection,
} from "./stationMap";
import { StationLinkAnalysis } from "./StationLinkAnalysis";
import { StationMapCanvas } from "./StationMapCanvas";
import { stationMapIDs } from "./stationMapIDs";
import { StationMapInspector } from "./StationMapInspector";
import { StationMapLegend, StationMapToolbar } from "./StationMapToolbar";
import { StationSiteNetwork } from "./StationSiteNetwork";
import { useStationMapScale } from "./useStationMapScale";
import { useStationMapSelection } from "./useStationMapSelection";
import "./station-map.css";
import "./station-map-canvas.css";
import "./station-map-inspector.css";
import "./station-link-stats.css";
import "./station-link-charts.css";
import "./station-link-distribution.css";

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

function MapCaption({ zh }: { zh: boolean }) {
  return (
    <footer className="station-map-caption">
      {bilingual(zh)(
        "出站从左侧站点发出，入站流回左侧站点。纵向链路以上方站点为准。Station 未采集丢包率。",
        "Outbound starts at the site on the left (or above for vertical links). Inbound flows back to that site. Station does not measure packet loss.",
      )}
    </footer>
  );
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
  const ids = stationMapIDs(useId());
  const mapRef = useRef<HTMLDivElement>(null);
  const [alerts, setAlerts] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const { scene, links, ranked } = useStationLinks(paths, inventory, labels.site, alerts);
  const selection = useStationMapSelection(ids, links, scene.cards);
  const scale = useStationMapScale(scene.width);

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
      style={{ "--station-map-ui-scale": scale.textScale } as CSSProperties}
    >
      <StationMapToolbar
        mapRef={mapRef} zh={zh} siteCount={scene.cards.length} linkCount={links.length}
        alerts={alerts} onAlerts={setAlerts} zoom={scale.zoom} onZoom={scale.setZoom}
      />
      <StationMapLegend zh={zh} />
      <div className="station-map-body">
        <StationMapCanvas
          ids={ids} scene={scene} links={links} selection={selection} scale={scale}
          history={history} now={now} siteLabel={labels.site} zh={zh} paused={paused}
        />
        <StationMapInspector
          ids={ids} links={ranked} alerts={alerts} selection={selection} siteLabel={labels.site} zh={zh}
          onInspect={inspect} onExpandAll={() => setExpanded(true)}
        />
      </div>
      <MapCaption zh={zh} />
      {selection.site && (
        <StationSiteNetwork
          key={selection.site.id} site={selection.site.id} headingID={ids.siteNetwork}
          inventory={members} scope={inventory} paths={stationPaths} labels={labels} zh={zh}
          back={selection.close} inspect={inspect}
        />
      )}
      <StationLinkAnalysis
        ids={ids} links={ranked} selection={selection} history={history} now={now}
        inventory={inventory} siteLabel={labels.site} expanded={expanded} zh={zh} onExpand={setExpanded}
      />
    </div>
  );
}

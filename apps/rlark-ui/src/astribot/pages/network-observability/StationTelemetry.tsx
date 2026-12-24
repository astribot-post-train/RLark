import { useId, useMemo, useState, type ReactNode } from "react";
import { onTabKeyDown } from "../../components/tabKeyboard";
import { useClusters } from "../../components/useClusters";
import { bilingual, type ZhEn } from "../../i18n";
import { stationClusterLabels } from "../../lib/stationOverview";
import { StationMap } from "./StationMap";
import type { StationNodeSelection } from "./stationMap";
import { StationOverview } from "./StationOverview";
import { useStationTelemetry } from "./useStationTelemetry";
import "./station-telemetry.css";

type View = "global" | "station";

const tabLabels: Record<View, ZhEn> = {
  global: ["全局拓扑", "Global topology"],
  station: ["节点路径", "Node paths"],
};

function TopologyTabs({
  id,
  view,
  zh,
  onView,
}: {
  id: string;
  view: View;
  zh: boolean;
  onView: (view: View) => void;
}) {
  const t = bilingual(zh);
  return (
    <div
      className="station-topology-tabs"
      role="tablist"
      aria-label={t("拓扑视图", "Topology views")}
    >
      {(["global", "station"] as const).map((tab) => (
        <button
          type="button"
          role="tab"
          id={`${id}-${tab}-tab`}
          key={tab}
          aria-selected={view === tab}
          aria-controls={`${id}-${tab}-panel`}
          tabIndex={view === tab ? 0 : -1}
          onClick={() => onView(tab)}
          onKeyDown={onTabKeyDown}
        >
          {t(...tabLabels[tab])}
        </button>
      ))}
    </div>
  );
}

function TopologyPanel({ id, tab, view, children }: {
  id: string;
  tab: View;
  view: View;
  children: ReactNode;
}) {
  return (
    <div role="tabpanel" id={`${id}-${tab}-panel`} aria-labelledby={`${id}-${tab}-tab`} hidden={view !== tab}>
      {children}
    </div>
  );
}

function NoStations({ loading, zh }: { loading: boolean; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <p className="station-muted" role="status">
      {loading
        ? t("加载 Station 上报…", "Loading Station reports…")
        : t("暂无可展示的 Station 节点", "No Station nodes to display")}
    </p>
  );
}

/** The view shown, and the pair of nodes the path view opens on. */
function useTopologyView(tabID: string) {
  const [view, setView] = useState<View>("global");
  // Every inspection is a visit of its own, so choosing the same pair again opens it anew.
  const [entry, setEntry] = useState<StationNodeSelection & { visit: number }>({ visit: 0 });
  const inspect = (selection: StationNodeSelection) => {
    setEntry((previous) => ({ ...selection, visit: previous.visit + 1 }));
    setView("station");
    requestAnimationFrame(() => document.getElementById(`${tabID}-station-tab`)?.focus());
  };
  return { view, setView, entry, inspect };
}

export function StationTelemetry({ zh, paused, cluster, node }: {
  zh: boolean;
  paused: boolean;
  cluster: string;
  node: string;
}) {
  const t = bilingual(zh);
  const clusters = useClusters();
  const tabID = useId();
  const { view, setView, entry, inspect } = useTopologyView(tabID);
  const { loading, failed, now, paths, mapPaths, overview, trends, linkHistory } =
    useStationTelemetry(paused, cluster, node);
  const labels = useMemo(() => stationClusterLabels(clusters, overview.nodes), [clusters, overview.nodes]);
  const hasStations = mapPaths.length > 0 || overview.scoped.length > 0;
  return (
    <section className="netobs-panel station-observability-panel" aria-labelledby="station-telemetry-heading">
      {failed && <p role="status">{t("无法刷新 Station 上报", "Could not refresh Station reports")}</p>}
      <div className="station-topology-header">
        <h2 id="station-telemetry-heading">{t("网络拓扑", "Network topology")}</h2>
        <TopologyTabs id={tabID} view={view} zh={zh} onView={setView} />
      </div>
      <TopologyPanel id={tabID} tab="global" view={view}>
        {hasStations ? (
          <StationMap
            paths={mapPaths} stationPaths={paths} members={overview.nodes} inventory={overview.scoped}
            labels={labels} history={linkHistory} now={now} zh={zh}
            paused={paused || view !== "global"} onInspect={inspect}
          />
        ) : (
          <NoStations loading={loading} zh={zh} />
        )}
      </TopologyPanel>
      <TopologyPanel id={tabID} tab="station" view={view}>
        <StationOverview
          key={entry.visit} entry={entry} data={overview} labels={labels} trends={trends} trendNow={now}
          loading={loading} zh={zh} paused={paused || view !== "station"}
        />
      </TopologyPanel>
    </section>
  );
}

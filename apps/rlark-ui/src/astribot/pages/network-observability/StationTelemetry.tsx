import { useId, useMemo, useState, type KeyboardEvent } from "react";
import { useClusters } from "../../components/useClusters";
import { bilingual } from "../../i18n";
import { stationClusterLabels } from "../../lib/stationOverview";
import { StationMap, type StationNodeSelection } from "./StationMap";
import type { LabelPair } from "./stationMap";
import { StationOverview } from "./StationOverview";
import { useStationTelemetry } from "./useStationTelemetry";
import "./station-telemetry.css";

type View = "global" | "station";

const tabLabels: Record<View, LabelPair> = {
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
  const other = view === "global" ? "station" : "global";
  const keyTargets: Record<string, View | undefined> = {
    ArrowLeft: other,
    ArrowRight: other,
    Home: "global",
    End: "station",
  };
  const onKeyDown = (event: KeyboardEvent) => {
    const next = keyTargets[event.key];
    if (!next) return;
    event.preventDefault();
    onView(next);
    document.getElementById(`${id}-${next}-tab`)?.focus();
  };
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
          onKeyDown={onKeyDown}
        >
          {t(...tabLabels[tab])}
        </button>
      ))}
    </div>
  );
}

export function StationTelemetry({
  zh,
  paused,
  cluster,
  node,
}: {
  zh: boolean;
  paused: boolean;
  cluster: string;
  node: string;
}) {
  const t = bilingual(zh);
  const clusters = useClusters();
  const tabID = useId();
  const [view, setView] = useState<View>("global");
  // Every inspection is a visit of its own, so choosing the same pair again opens it anew.
  const [entry, setEntry] = useState<StationNodeSelection & { visit: number }>({
    visit: 0,
  });
  const { loading, failed, now, paths, mapPaths, overview, trends, linkHistory } =
    useStationTelemetry(paused, cluster, node);
  const labels = useMemo(
    () => stationClusterLabels(clusters, overview.nodes),
    [clusters, overview.nodes],
  );
  const inspect = (selection: StationNodeSelection) => {
    setEntry((previous) => ({ ...selection, visit: previous.visit + 1 }));
    setView("station");
    requestAnimationFrame(() =>
      document.getElementById(`${tabID}-station-tab`)?.focus(),
    );
  };
  return (
    <section
      className="netobs-panel station-observability-panel"
      aria-labelledby="station-telemetry-heading"
    >
      {failed && (
        <p role="status">
          {t("无法刷新 Station 上报", "Could not refresh Station reports")}
        </p>
      )}
      <div className="station-topology-header">
        <h2 id="station-telemetry-heading">{t("网络拓扑", "Network topology")}</h2>
        <TopologyTabs id={tabID} view={view} zh={zh} onView={setView} />
      </div>
      <div
        role="tabpanel"
        id={`${tabID}-global-panel`}
        aria-labelledby={`${tabID}-global-tab`}
        hidden={view !== "global"}
      >
        {mapPaths.length > 0 || overview.scoped.length > 0 ? (
          <StationMap
            paths={mapPaths}
            stationPaths={paths}
            members={overview.nodes}
            history={linkHistory}
            now={now}
            inventory={overview.scoped}
            labels={labels}
            zh={zh}
            paused={paused || view !== "global"}
            onInspect={inspect}
          />
        ) : (
          <p className="station-muted" role="status">
            {loading
              ? t("加载 Station 上报…", "Loading Station reports…")
              : t("暂无可展示的 Station 节点", "No Station nodes to display")}
          </p>
        )}
      </div>
      <div
        role="tabpanel"
        id={`${tabID}-station-panel`}
        aria-labelledby={`${tabID}-station-tab`}
        hidden={view !== "station"}
      >
        <StationOverview
          key={entry.visit}
          entry={entry}
          zh={zh}
          data={overview}
          labels={labels}
          trends={trends}
          trendNow={now}
          loading={loading}
          paused={paused || view !== "station"}
        />
      </div>
    </section>
  );
}

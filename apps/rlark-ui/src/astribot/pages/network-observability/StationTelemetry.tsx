import { useEffect, useId, useMemo, useState } from "react";
import { stationsApi, type StationItem } from "../../api";
import { useClusters } from "../../components/useClusters";
import {
  stationTelemetryFreshnessMs,
  stationTelemetryPaths,
  stationTelemetrySample,
  type StationTelemetryPath,
} from "../../lib/stationTelemetry";
import {
  buildStationOverview,
  stationClusterLabels,
} from "../../lib/stationOverview";
import {
  recordStationTrends,
  type StationTrends,
} from "../../lib/stationTrends";
import { StationMap, type StationNodeSelection } from "./StationMap";
import { StationOverview } from "./StationOverview";
import {
  recordStationLinkHistory,
  type StationLinkHistory,
} from "./stationMap";

function stationMapPaths(
  paths: StationTelemetryPath[],
  overview: ReturnType<typeof buildStationOverview>,
  cluster: string,
  node: string,
) {
  return paths.filter(
    (path) =>
      overview.members.has(path.destination) &&
      (!cluster || path.sourceCluster === cluster) &&
      (!node || path.sourceNode === node),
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
  const clusters = useClusters();
  const tabID = useId();
  const [tab, setTab] = useState<"global" | "station">("global");
  const [entry, setEntry] = useState<StationNodeSelection & { visit: number }>({
    visit: 0,
  });
  const [snapshot, setSnapshot] = useState<{
    items: StationItem[];
    paths: StationTelemetryPath[];
    trends: StationTrends;
    linkHistory: StationLinkHistory;
    scope: string;
    now: number;
  } | null>(null);
  const [failed, setFailed] = useState(false);
  const scope = JSON.stringify([cluster, node]);
  useEffect(() => {
    if (paused) return;
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        let next: string | undefined;
        const seen = new Set<string>();
        const items: StationItem[] = [];
        do {
          if (next && seen.has(next))
            throw new Error("Station pagination did not advance");
          if (next) seen.add(next);
          const result = await stationsApi.list(
            { limit: "200", continue: next },
            abort.signal,
          );
          items.push(...result.items);
          next = result.continue;
        } while (next && !abort.signal.aborted);
        if (!abort.signal.aborted) {
          const now = Date.now();
          const current = stationTelemetryPaths(items, now);
          setSnapshot((previous) => {
            const paths = stationTelemetrySample(
              previous?.paths ?? [],
              current,
            );
            const overview = buildStationOverview(items, paths, cluster, node);
            return {
              items,
              paths,
              trends: recordStationTrends(previous?.trends, paths, now),
              linkHistory: recordStationLinkHistory(
                previous?.scope === scope ? previous.linkHistory : undefined,
                stationMapPaths(paths, overview, cluster, node),
                overview.scoped,
                now,
              ),
              scope,
              now,
            };
          });
          setFailed(false);
        }
      } catch {
        if (!abort.signal.aborted) {
          setFailed(true);
          const now = Date.now();
          setSnapshot(
            (previous) =>
              previous && {
                ...previous,
                now,
                trends: recordStationTrends(previous.trends, [], now),
                linkHistory: recordStationLinkHistory(
                  previous.linkHistory,
                  [],
                  [],
                  now,
                ),
                paths: previous.paths.map((path) =>
                  now - Date.parse(path.observedAt) >
                  stationTelemetryFreshnessMs
                    ? { ...path, stale: true }
                    : path,
                ),
              },
          );
        }
      } finally {
        if (!abort.signal.aborted)
          timer = setTimeout(() => void read(), 30_000);
      }
    }
    void read();
    return () => {
      abort.abort();
      clearTimeout(timer);
    };
  }, [paused, cluster, node, scope]);

  const overview = useMemo(
    () =>
      buildStationOverview(
        snapshot?.items ?? [],
        snapshot?.paths ?? [],
        cluster,
        node,
      ),
    [snapshot, cluster, node],
  );
  const labels = useMemo(
    () => stationClusterLabels(clusters, overview.nodes),
    [clusters, overview.nodes],
  );
  const inventory = overview.scoped;
  const stationPaths = snapshot?.paths;
  const rows = useMemo(
    () => stationMapPaths(snapshot?.paths ?? [], overview, cluster, node),
    [snapshot, overview, cluster, node],
  );
  const inspect = (selection: StationNodeSelection) => {
    setEntry((previous) => ({ ...selection, visit: previous.visit + 1 }));
    setTab("station");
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
          {zh ? "无法刷新 Station 上报" : "Could not refresh Station reports"}
        </p>
      )}
      <div className="station-topology-header">
        <h2 id="station-telemetry-heading">
          {zh ? "网络拓扑" : "Network topology"}
        </h2>
        <div
          className="station-topology-tabs"
          role="tablist"
          aria-label={zh ? "拓扑视图" : "Topology views"}
        >
          {(["global", "station"] as const).map((view) => (
            <button
              type="button"
              role="tab"
              id={`${tabID}-${view}-tab`}
              key={view}
              aria-selected={tab === view}
              aria-controls={`${tabID}-${view}-panel`}
              tabIndex={tab === view ? 0 : -1}
              onClick={() => setTab(view)}
              onKeyDown={(event) => {
                if (
                  !["ArrowLeft", "ArrowRight", "Home", "End"].includes(
                    event.key,
                  )
                )
                  return;
                event.preventDefault();
                const next =
                  event.key === "Home"
                    ? "global"
                    : event.key === "End"
                      ? "station"
                      : view === "global"
                        ? "station"
                        : "global";
                setTab(next);
                document.getElementById(`${tabID}-${next}-tab`)?.focus();
              }}
            >
              {view === "global"
                ? zh
                  ? "全局拓扑"
                  : "Global topology"
                : zh
                  ? "节点路径"
                  : "Node paths"}
            </button>
          ))}
        </div>
      </div>
      <div
        role="tabpanel"
        id={`${tabID}-global-panel`}
        aria-labelledby={`${tabID}-global-tab`}
        hidden={tab !== "global"}
      >
        {rows.length > 0 || inventory.length > 0 ? (
          <StationMap
            paths={rows}
            stationPaths={stationPaths ?? rows}
            members={overview.nodes}
            history={
              snapshot?.scope === scope ? snapshot.linkHistory : undefined
            }
            now={snapshot?.now ?? 0}
            inventory={inventory}
            labels={labels}
            zh={zh}
            paused={paused || tab !== "global"}
            onInspect={inspect}
          />
        ) : (
          <p className="station-muted" role="status">
            {snapshot || failed
              ? zh
                ? "暂无可展示的 Station 节点"
                : "No Station nodes to display"
              : zh
                ? "加载 Station 上报…"
                : "Loading Station reports…"}
          </p>
        )}
      </div>
      <div
        role="tabpanel"
        id={`${tabID}-station-panel`}
        aria-labelledby={`${tabID}-station-tab`}
        hidden={tab !== "station"}
      >
        <StationOverview
          key={entry.visit}
          entry={entry}
          zh={zh}
          data={overview}
          labels={labels}
          trends={snapshot?.trends}
          trendNow={snapshot?.now ?? 0}
          loading={!snapshot && !failed}
          paused={paused || tab !== "station"}
        />
      </div>
    </section>
  );
}

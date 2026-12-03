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
import { StationMap } from "./StationMap";
import { StationOverview } from "./StationOverview";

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
  const [snapshot, setSnapshot] = useState<{
    items: StationItem[];
    paths: StationTelemetryPath[];
    trends: StationTrends;
    now: number;
  } | null>(null);
  const [failed, setFailed] = useState(false);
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
            return {
              items,
              paths,
              trends: recordStationTrends(previous?.trends, paths, now),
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
  }, [paused]);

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
  const includeShenzhen = overview.nodes.some(
    (member) => member.cluster === cluster && member.site === "shenzhen",
  );
  const inventory = overview.nodes.filter(
    (member) =>
      (!cluster || member.cluster === cluster) &&
      (!node || member.node === node) &&
      (includeShenzhen || member.site !== "shenzhen"),
  );
  const rows = (snapshot?.paths ?? []).filter((row) => {
    const destination = overview.members.get(row.destination);
    return (
      destination &&
      (!cluster || row.sourceCluster === cluster) &&
      (!node || row.sourceNode === node) &&
      (includeShenzhen ||
        (row.sourceSite !== "shenzhen" && destination.site !== "shenzhen"))
    );
  });
  return (
    <section
      className="netobs-panel station-observability-panel"
      aria-labelledby="station-telemetry-heading"
    >
      <div className="netobs-panel-head">
        <div className="netobs-panel-title">
          <h2 id="station-telemetry-heading">
            {zh ? "网络拓扑" : "Network topology"}
          </h2>
        </div>
      </div>
      {failed && (
        <p role="status">
          {zh ? "无法刷新 Station 上报" : "Could not refresh Station reports"}
        </p>
      )}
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
                !["ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)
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
                ? "Station 拓扑"
                : "Station topology"}
          </button>
        ))}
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
            inventory={inventory}
            labels={labels}
            zh={zh}
            paused={paused || tab !== "global"}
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

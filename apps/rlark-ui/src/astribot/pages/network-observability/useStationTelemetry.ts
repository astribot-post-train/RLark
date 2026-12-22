import { useEffect, useMemo, useState } from "react";
import { stationsApi, type StationItem } from "../../api";
import { buildStationOverview } from "../../lib/stationOverview";
import {
  stationTelemetryFreshnessMs,
  stationTelemetryPaths,
  stationTelemetrySample,
  type StationTelemetryPath,
} from "../../lib/stationTelemetry";
import { recordStationTrends, type StationTrends } from "../../lib/stationTrends";
import { recordStationLinkHistory, type StationLinkHistory } from "./linkHistory";

const pollMs = 30_000;

type Scope = { cluster: string; node: string };
type Snapshot = {
  items: StationItem[];
  paths: StationTelemetryPath[];
  trends: StationTrends;
  linkHistory: StationLinkHistory;
  scope: string;
  now: number;
};

const scopeKey = ({ cluster, node }: Scope) => JSON.stringify([cluster, node]);

/** The paths the map draws: from the nodes in scope to any enrolled one. */
function stationMapPaths(
  paths: StationTelemetryPath[],
  overview: ReturnType<typeof buildStationOverview>,
  { cluster, node }: Scope,
) {
  return paths.filter(
    (path) =>
      overview.members.has(path.destination) &&
      (!cluster || path.sourceCluster === cluster) &&
      (!node || path.sourceNode === node),
  );
}

async function listStations(signal: AbortSignal) {
  const items: StationItem[] = [];
  const seen = new Set<string>();
  let next: string | undefined;
  do {
    if (next && seen.has(next)) throw new Error("Station pagination did not advance");
    if (next) seen.add(next);
    const page = await stationsApi.list({ limit: "200", continue: next }, signal);
    items.push(...page.items);
    next = page.continue;
  } while (next);
  return items;
}

function nextSnapshot(
  previous: Snapshot | null,
  items: StationItem[],
  scope: Scope,
  now: number,
): Snapshot {
  const paths = stationTelemetrySample(
    previous?.paths ?? [],
    stationTelemetryPaths(items, now),
  );
  const overview = buildStationOverview(items, paths, scope.cluster, scope.node);
  const key = scopeKey(scope);
  return {
    items,
    paths,
    trends: recordStationTrends(previous?.trends, paths, now),
    linkHistory: recordStationLinkHistory(
      previous?.scope === key ? previous.linkHistory : undefined,
      stationMapPaths(paths, overview, scope),
      now,
    ),
    scope: key,
    now,
  };
}

/** The last reports after a failed read: they stay, turn stale with age, and leave a gap in every trend. */
function agedSnapshot(previous: Snapshot, now: number): Snapshot {
  return {
    ...previous,
    now,
    trends: recordStationTrends(previous.trends, [], now),
    linkHistory: recordStationLinkHistory(previous.linkHistory, [], now),
    paths: previous.paths.map((path) =>
      now - Date.parse(path.observedAt) > stationTelemetryFreshnessMs
        ? { ...path, stale: true }
        : path,
    ),
  };
}

/** Polls every station's report and derives what the topology and the path views show of them. */
export function useStationTelemetry(paused: boolean, cluster: string, node: string) {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    if (paused) return;
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function read() {
      try {
        const items = await listStations(abort.signal);
        if (abort.signal.aborted) return;
        const now = Date.now();
        setSnapshot((previous) => nextSnapshot(previous, items, { cluster, node }, now));
        setFailed(false);
      } catch {
        if (abort.signal.aborted) return;
        const now = Date.now();
        setSnapshot((previous) => previous && agedSnapshot(previous, now));
        setFailed(true);
      }
      timer = setTimeout(() => void read(), pollMs);
    }
    void read();
    return () => {
      abort.abort();
      clearTimeout(timer);
    };
  }, [paused, cluster, node]);

  const paths = useMemo(() => snapshot?.paths ?? [], [snapshot]);
  const overview = useMemo(
    () => buildStationOverview(snapshot?.items ?? [], paths, cluster, node),
    [snapshot, paths, cluster, node],
  );
  const mapPaths = useMemo(
    () => stationMapPaths(paths, overview, { cluster, node }),
    [paths, overview, cluster, node],
  );
  const inScope = snapshot?.scope === scopeKey({ cluster, node });
  return {
    loading: !snapshot,
    failed,
    now: snapshot?.now ?? 0,
    paths,
    mapPaths,
    overview,
    trends: snapshot?.trends,
    linkHistory: inScope ? snapshot?.linkHistory : undefined,
  };
}

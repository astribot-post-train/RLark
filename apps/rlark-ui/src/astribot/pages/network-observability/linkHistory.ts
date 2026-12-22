import type { StationTelemetryPath } from "../../lib/stationTelemetry.js";
import { stationTrendWindowMs } from "../../lib/stationTrends.js";
import { stationLinkMetrics, stationPathLink } from "./stationMap.js";

export type StationLinkPoint = ReturnType<typeof stationLinkMetrics> & {
  time: number;
};
export type StationLinkMetric = "outbound" | "inbound" | "maxRttMs";
type StationLinkHistoryEntry = {
  reports: string;
  points: StationLinkPoint[];
  trafficPendingSince?: number;
};
export type StationLinkHistory = ReadonlyMap<string, StationLinkHistoryEntry>;

// Two readings further apart than this have a missed poll between them, so no line joins them.
const traceGapMs = 65_000;

export function stationLinkTrendMetrics(
  samples: StationLinkPoint[],
): StationLinkMetric[] {
  return (["outbound", "inbound", "maxRttMs"] as const).filter(
    (key) => samples.filter((point) => point[key] !== undefined).length >= 2,
  );
}

export function stationLinkPlotStart(
  samples: StationLinkPoint[],
  now: number,
): number {
  return Math.max(
    now - stationTrendWindowMs,
    Math.min(now - 60_000, samples[0]?.time ?? now),
  );
}

/** One metric's line and points in percent of the plot, from zero up to maximum. */
export function stationLinkTrace(
  samples: StationLinkPoint[],
  metric: StationLinkMetric,
  maximum: number,
  x: (time: number) => number,
) {
  let line = "";
  let last: number | undefined;
  const points = [];
  for (const { time, [metric]: value } of samples) {
    if (value === undefined) {
      last = undefined;
      continue;
    }
    const cx = x(time);
    const cy = maximum ? 100 - (value / maximum) * 100 : 100;
    const joined = last !== undefined && time - last <= traceGapMs;
    line += `${joined ? "L" : "M"} ${cx} ${cy} `;
    points.push({ cx, cy, value, time });
    last = time;
  }
  return { line, points };
}

export function stationLinkTrafficPending(
  link: StationLinkHistoryEntry | undefined,
  now: number,
): boolean {
  return (
    link?.trafficPendingSince !== undefined &&
    now - link.trafficPendingSince < 90_000
  );
}

/** The paths between two sites, by link. */
function groupPathsByLink(paths: StationTelemetryPath[]) {
  const groups = new Map<
    string,
    { reference: string; paths: StationTelemetryPath[] }
  >();
  for (const path of paths) {
    if (path.sourceSite === path.destinationSite) continue;
    const { id, from } = stationPathLink(path);
    const group = groups.get(id) ?? { reference: from, paths: [] };
    group.paths.push(path);
    groups.set(id, group);
  }
  return groups;
}

function reportsKey(paths: StationTelemetryPath[]): string {
  return JSON.stringify(
    paths
      .map((path) =>
        JSON.stringify([
          path.source,
          path.destination,
          path.counterIdentity,
          path.observedAt,
          path.stale,
        ]),
      )
      .sort(),
  );
}

const hasFreshCounters = (path: StationTelemetryPath) =>
  path.wireguardPeer &&
  !path.stale &&
  (path.sentBytes !== undefined || path.receivedBytes !== undefined);

function reportedLink(
  last: StationLinkHistoryEntry | undefined,
  points: StationLinkPoint[],
  { reference, paths }: { reference: string; paths: StationTelemetryPath[] },
  now: number,
): StationLinkHistoryEntry {
  const reports = reportsKey(paths);
  const metrics = stationLinkMetrics(paths, reference);
  if (!points.length || reports !== last?.reports)
    points.push({ time: now, ...metrics });
  const pending =
    metrics.traffic === undefined && paths.some(hasFreshCounters);
  return {
    reports,
    points,
    trafficPendingSince: pending ? (last?.trafficPendingSince ?? now) : undefined,
  };
}

/** A link nobody reported this time gets one empty point, so its line breaks there. */
function unreportedLink(
  last: StationLinkHistoryEntry,
  points: StationLinkPoint[],
  now: number,
): StationLinkHistoryEntry {
  const { traffic, maxRttMs } = points.at(-1)!;
  if (traffic !== undefined || maxRttMs !== undefined) {
    points.push({
      time: now,
      traffic: undefined,
      outbound: undefined,
      inbound: undefined,
      maxRttMs: undefined,
    });
  }
  return { reports: last.reports, points };
}

export function recordStationLinkHistory(
  previous: StationLinkHistory | undefined,
  paths: StationTelemetryPath[],
  now: number,
): StationLinkHistory {
  const cutoff = now - stationTrendWindowMs;
  const groups = groupPathsByLink(paths);
  const history = new Map<string, StationLinkHistoryEntry>();
  for (const id of new Set([...(previous?.keys() ?? []), ...groups.keys()])) {
    const last = previous?.get(id);
    const points = last?.points.filter(({ time }) => time >= cutoff) ?? [];
    const group = groups.get(id);
    if (group) history.set(id, reportedLink(last, points, group, now));
    else if (last && points.length)
      history.set(id, unreportedLink(last, points, now));
  }
  return history;
}

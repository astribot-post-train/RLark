import type { StationTelemetryPath } from "./stationTelemetry.js";

export const stationTrendWindowMs = 5 * 60_000;
const stationTrendGapMs = 65_000;

type StationTrendPoint = {
  time: number;
  rtt?: number;
  upload?: number;
  download?: number;
};
type StationTrend = { identity: string; points: StationTrendPoint[] };
export type StationTrends = ReadonlyMap<string, StationTrend>;
export type StationTrendMetric = "rtt" | "upload" | "download";

const key = (source: string, destination: string) =>
  JSON.stringify([source, destination]);

export function recordStationTrends(
  previous: StationTrends | undefined,
  paths: StationTelemetryPath[],
  now: number,
): StationTrends {
  const cutoff = now - stationTrendWindowMs;
  const next = new Map<string, StationTrend>();
  for (const [id, trend] of previous ?? []) {
    const points = trend.points.filter(({ time }) => time >= cutoff);
    if (points.length) next.set(id, { ...trend, points });
  }
  for (const path of paths) {
    if (!path.wireguardPeer || path.stale) continue;
    const time = Date.parse(path.observedAt);
    if (!Number.isFinite(time) || time < cutoff || time > now) continue;
    const id = key(path.source, path.destination);
    const existing = next.get(id);
    const last = existing?.points.at(-1);
    if (last && time <= last.time) continue;
    const points =
      existing?.identity === path.counterIdentity ? existing.points : [];
    const seconds = path.sampleSeconds || 0;
    next.set(id, {
      identity: path.counterIdentity,
      points: [
        ...points,
        {
          time,
          rtt:
            path.connected === true && path.responseUs !== undefined
              ? path.responseUs / 1000
              : undefined,
          upload:
            seconds > 0 && path.sentDelta !== undefined
              ? path.sentDelta / seconds
              : undefined,
          download:
            seconds > 0 && path.receivedDelta !== undefined
              ? path.receivedDelta / seconds
              : undefined,
        },
      ],
    });
  }
  return next;
}

export function stationSegmentTrend(
  trends: StationTrends | undefined,
  source: string,
  destination: string,
) {
  return trends?.get(key(source, destination))?.points ?? [];
}

export function stationTrendPlot(
  samples: StationTrendPoint[],
  metric: StationTrendMetric,
  now: number,
) {
  const recent = samples.filter(
    ({ time }) => time >= now - stationTrendWindowMs && time <= now,
  );
  const values = recent.flatMap((sample) => {
    const value = sample[metric];
    return value !== undefined && Number.isFinite(value) ? [value] : [];
  });
  if (!values.length) return { path: "", points: [] };
  const min = Math.min(...values);
  const max = Math.max(...values);
  let line = "";
  let last: number | undefined;
  const points = [];
  for (const sample of recent) {
    const value = sample[metric];
    if (value === undefined || !Number.isFinite(value)) {
      last = undefined;
      continue;
    }
    const x =
      2 +
      ((sample.time - now + stationTrendWindowMs) / stationTrendWindowMs) * 108;
    const y = max === min ? 8 : 14 - ((value - min) / (max - min)) * 12;
    line += ` ${last === undefined || sample.time - last > stationTrendGapMs ? "M" : "L"} ${x} ${y}`;
    points.push({ x, y, value, time: sample.time });
    last = sample.time;
  }
  return { path: line.trim(), points };
}

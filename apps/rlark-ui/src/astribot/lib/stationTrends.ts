import { stationDirectionKey, stationLinkRates, type StationTelemetryPath } from "./stationTelemetry.js";

export const stationTrendWindowMs = 5 * 60_000;
// Two readings further apart than this have a missed poll between them, so no line joins them.
export const stationTrendGapMs = 65_000;

type StationTrendPoint = {
  time: number;
  rtt?: number;
  upload?: number;
  download?: number;
};
type StationTrend = { identity: string; points: StationTrendPoint[] };
export type StationTrends = ReadonlyMap<string, StationTrend>;
export type StationTrendMetric = "rtt" | "upload" | "download";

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
    const id = stationDirectionKey(path);
    const existing = next.get(id);
    const last = existing?.points.at(-1);
    if (last && time <= last.time) continue;
    const points =
      existing?.identity === path.counterIdentity ? existing.points : [];
    const rtt =
      path.connected && path.responseUs !== undefined ? path.responseUs / 1000 : undefined;
    const point = { time, rtt, ...stationLinkRates(path) };
    next.set(id, { identity: path.counterIdentity, points: [...points, point] });
  }
  return next;
}

export function stationSegmentTrend(
  trends: StationTrends | undefined,
  source: string,
  destination: string,
) {
  return trends?.get(stationDirectionKey({ source, destination }))?.points ?? [];
}

// The samples of the last five minutes: what the page shows ages while no new report comes in.
export function recentTrendSamples(samples: StationTrendPoint[], now: number) {
  return samples.filter(({ time }) => time >= now - stationTrendWindowMs && time <= now);
}

/** The line through the samples and a point at each; it breaks at a missing reading and after a missed poll. */
export function traceSamples<Sample extends { time: number }>(
  samples: Sample[],
  read: (sample: Sample) => number | undefined,
  scale: { x: (time: number) => number; y: (value: number) => number },
) {
  let line = "";
  let last: number | undefined;
  const points = [];
  for (const sample of samples) {
    const { time } = sample;
    const value = read(sample);
    if (value === undefined) {
      last = undefined;
      continue;
    }
    const point = { x: scale.x(time), y: scale.y(value), value, time };
    const joined = last !== undefined && time - last <= stationTrendGapMs;
    line += `${joined ? "L" : "M"} ${point.x} ${point.y} `;
    points.push(point);
    last = time;
  }
  return { line, points };
}

// Where a segment's trend is drawn in its 112 by 16 picture: from lowest to highest reading, or on the middle line when
// all are the same.
export const trendPlot = { left: 2, width: 108, bottom: 14, height: 12, middle: 8 };

/** The trend of one metric over the window that ends now, of the samples in it (recentTrendSamples). */
export function stationTrendPlot(
  samples: StationTrendPoint[],
  metric: StationTrendMetric,
  now: number,
) {
  const values = samples.flatMap((sample) => sample[metric] ?? []);
  const min = Math.min(...values);
  const max = Math.max(...values);
  const { left, width, bottom, height, middle } = trendPlot;
  const { line, points } = traceSamples(samples, (sample) => sample[metric], {
    x: (time) => left + ((time - now + stationTrendWindowMs) / stationTrendWindowMs) * width,
    y: (value) => (max === min ? middle : bottom - ((value - min) / (max - min)) * height),
  });
  return { path: line, points };
}

import type { NetworkSamplePoint } from "../network-observability/api.js";
import { calculateNoReplyRate, type NetworkTrendMetric } from "./networkObservability.js";

function trendValue(point: NetworkSamplePoint, metric: NetworkTrendMetric): number | null {
  if (metric === "rtt") return point.probe?.rttP95Ms ?? null;
  if (metric === "loss") {
    const ratio = calculateNoReplyRate(point.probe);
    return ratio == null ? null : Number((ratio * 100).toFixed(2));
  }
  const bps = metric === "up" ? point.business?.upBps : point.business?.downBps;
  return bps == null ? null : Number((bps / 1_000_000).toFixed(3));
}

// Loss is a percentage, capped at 100; the others get a quarter of headroom, and an all-zero series a unit scale.
function axisMaximum(largest: number, metric: NetworkTrendMetric): number {
  if (metric === "loss") return Math.min(100, Math.max(1, largest * 1.25));
  return largest === 0 ? 1 : largest * 1.25;
}

// The readings of one metric over the samples, and the top of the axis they are drawn on; null when there is none.
export function extractTrendSeries(points: NetworkSamplePoint[], metric: NetworkTrendMetric) {
  const probed = metric === "rtt" || metric === "loss";
  const mapped = points.map((point) => ({
    windowStart: point.windowStart,
    value: trendValue(point, metric),
    stale: (probed ? point.probe : point.business)?.state === "stale",
  }));
  const values = mapped.flatMap((point) => point.value ?? []);
  return {
    points: mapped,
    maxValue: values.length ? axisMaximum(Math.max(...values), metric) : null,
  };
}

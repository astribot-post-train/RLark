import type { NetworkSamplePoint, NetworkSourceState } from "../network-observability/api.js";
import { calculateNoReplyRate, type NetworkTrendMetric } from "./networkObservability.js";

export interface TopologyLabelAnchor {
  id: string;
  x: number;
  y: number;
}

export interface TopologyLabelPosition {
  x: number;
  y: number;
}

export interface TopologyLabelObstacle extends TopologyLabelPosition {
  width: number;
  height: number;
}

/** Place fixed-size edge labels clear of centered obstacles and other labels. */
export function layoutTopologyLabels(
  anchors: TopologyLabelAnchor[],
  width: number,
  obstacles: readonly TopologyLabelObstacle[] = [],
  labelWidth = 122,
  labelHeight = 40,
  gap = 8,
): { positions: Map<string, TopologyLabelPosition>; height: number } {
  const positions = new Map<string, TopologyLabelPosition>();
  const occupied: TopologyLabelPosition[] = [];
  const step = labelHeight + gap;
  const margin = labelWidth / 2 + 8;
  const obstacleBottom = obstacles.reduce(
    (bottom, obstacle) => Math.max(bottom, obstacle.y + obstacle.height / 2),
    0,
  );
  let height = 0;

  for (const anchor of anchors) {
    const maxRing = anchors.length * 2 + 4;
    let position: TopologyLabelPosition | undefined;
    for (let ring = 0; ring <= maxRing && !position; ring++) {
      const candidates =
        ring === 0
          ? [{ x: anchor.x, y: anchor.y }]
          : Array.from({ length: ring * 8 }, (_, index) => {
              const angle = (index * Math.PI * 2) / (ring * 8);
              const distance = ring * step;
              return {
                x: anchor.x + Math.cos(angle) * distance,
                y: anchor.y + Math.sin(angle) * distance,
              };
            });
      position = candidates.find(
        (candidate) =>
          candidate.x >= margin &&
          candidate.x <= width - margin &&
          candidate.y >= labelHeight / 2 + 8 &&
          obstacles.every(
            (obstacle) =>
              Math.abs(candidate.x - obstacle.x) >=
                (labelWidth + obstacle.width) / 2 ||
              Math.abs(candidate.y - obstacle.y) >=
                (labelHeight + obstacle.height) / 2,
          ) &&
          occupied.every(
            (other) =>
              Math.abs(candidate.x - other.x) >= labelWidth + gap ||
              Math.abs(candidate.y - other.y) >= labelHeight + gap,
          ),
      );
    }
    position ??= {
      x: width / 2,
      y: Math.max(obstacleBottom + labelHeight / 2 + 8, height + step),
    };
    positions.set(anchor.id, position);
    occupied.push(position);
    height = Math.max(height, position.y + labelHeight / 2 + 8);
  }
  return { positions, height: Math.max(height, labelHeight + 16) };
}

export interface TrendSeriesPoint {
  windowStart: string;
  windowEnd: string;
  value: number | null;
  stale: boolean;
  sourceState: NetworkSourceState | null;
}

export interface TrendSeries {
  points: TrendSeriesPoint[];
  maxValue: number | null;
  hasValues: boolean;
  staleCount: number;
  missingCount: number;
}

function trendValue(point: NetworkSamplePoint, metric: NetworkTrendMetric): number | null {
  if (metric === "rtt") return point.probe?.rttP95Ms ?? null;
  if (metric === "loss") {
    const ratio = calculateNoReplyRate(point.probe);
    return ratio == null ? null : Number((ratio * 100).toFixed(2));
  }
  const bps = metric === "up" ? point.business?.upBps : point.business?.downBps;
  return bps == null ? null : Number((bps / 1_000_000).toFixed(3));
}

export function extractTrendSeries(points: NetworkSamplePoint[], metric: NetworkTrendMetric): TrendSeries {
  const mapped: TrendSeriesPoint[] = points.map((point) => {
    const source = metric === "rtt" || metric === "loss" ? point.probe : point.business;
    return {
      windowStart: point.windowStart,
      windowEnd: point.windowEnd,
      value: trendValue(point, metric),
      stale: source?.state === "stale",
      sourceState: source?.state ?? null,
    };
  });
  const numericValues = mapped
    .map((item) => item.value)
    .filter((value): value is number => value != null && Number.isFinite(value));
  const rawMax = numericValues.length > 0 ? Math.max(...numericValues) : null;
  // Loss is a percentage, capped at 100; the others get a quarter of headroom, and an all-zero series a unit scale.
  let maxValue: number | null = null;
  if (rawMax != null) maxValue = metric === "loss" ? Math.min(100, Math.max(1, rawMax * 1.25)) : rawMax === 0 ? 1 : rawMax * 1.25;
  return {
    points: mapped,
    maxValue,
    hasValues: numericValues.length > 0,
    staleCount: mapped.filter((item) => item.stale).length,
    missingCount: mapped.filter((item) => item.value == null).length,
  };
}

import type { NetworkSamplePoint } from "../network-observability/api.js";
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

const EDGE_MARGIN = 8;

/** Eight more positions on every ring around an anchor; ring 0 is the anchor itself. */
function ringPositions(anchor: TopologyLabelPosition, ring: number, step: number): TopologyLabelPosition[] {
  if (ring === 0) return [{ x: anchor.x, y: anchor.y }];
  const distance = ring * step;
  return Array.from({ length: ring * 8 }, (_, index) => {
    const angle = (index * Math.PI * 2) / (ring * 8);
    return { x: anchor.x + Math.cos(angle) * distance, y: anchor.y + Math.sin(angle) * distance };
  });
}

const apart = (a: TopologyLabelPosition, b: TopologyLabelPosition, width: number, height: number) =>
  Math.abs(a.x - b.x) >= width || Math.abs(a.y - b.y) >= height;

/** Place fixed-size edge labels clear of centered obstacles and other labels. */
export function layoutTopologyLabels(
  anchors: TopologyLabelAnchor[],
  width: number,
  obstacles: readonly TopologyLabelObstacle[],
  labelWidth: number,
  labelHeight: number,
  gap: number,
): { positions: Map<string, TopologyLabelPosition>; height: number } {
  const positions = new Map<string, TopologyLabelPosition>();
  const below = labelHeight / 2 + EDGE_MARGIN;
  const margin = labelWidth / 2 + EDGE_MARGIN;
  const obstacleBottom = Math.max(0, ...obstacles.map((obstacle) => obstacle.y + obstacle.height / 2));
  const maxRing = anchors.length * 2 + 4;
  let height = 0;

  const isFree = (at: TopologyLabelPosition) =>
    at.x >= margin &&
    at.x <= width - margin &&
    at.y >= below &&
    obstacles.every((obstacle) => apart(at, obstacle, (labelWidth + obstacle.width) / 2, (labelHeight + obstacle.height) / 2)) &&
    [...positions.values()].every((label) => apart(at, label, labelWidth + gap, labelHeight + gap));

  for (const anchor of anchors) {
    let position: TopologyLabelPosition | undefined;
    for (let ring = 0; ring <= maxRing && !position; ring++) {
      position = ringPositions(anchor, ring, labelHeight + gap).find(isFree);
    }
    // No room around the anchor: under everything placed so far.
    position ??= { x: width / 2, y: Math.max(obstacleBottom + below, height + labelHeight + gap) };
    positions.set(anchor.id, position);
    height = Math.max(height, position.y + below);
  }
  return { positions, height: Math.max(height, labelHeight + 2 * EDGE_MARGIN) };
}

export interface TrendSeriesPoint {
  windowStart: string;
  value: number | null;
  stale: boolean;
}

export interface TrendSeries {
  points: TrendSeriesPoint[];
  maxValue: number | null;
  hasValues: boolean;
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

// Loss is a percentage, capped at 100; the others get a quarter of headroom, and an all-zero series a unit scale.
function axisMaximum(largest: number, metric: NetworkTrendMetric): number {
  if (metric === "loss") return Math.min(100, Math.max(1, largest * 1.25));
  return largest === 0 ? 1 : largest * 1.25;
}

export function extractTrendSeries(points: NetworkSamplePoint[], metric: NetworkTrendMetric): TrendSeries {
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
    hasValues: values.length > 0,
  };
}

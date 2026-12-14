import type {
  NetworkClusterRef,
  NetworkNodeRef,
  NetworkPathSummary,
  NetworkSamplePoint,
  NetworkSourceState,
} from "../../api.js";
import type { NetworkObservabilityScope } from "../../utils/route.js";
import {
  calculateNoReplyRate,
  classifyPathStatus,
  formatPercent,
  formatRateMbps,
  formatRttMs,
  isAnomalousPath,
  type NetworkMapMetric,
  type NetworkTrendMetric,
  type OverlayLayers,
} from "./networkObservability.js";

export interface ClusterTopologyNode {
  id: string;
  name: string;
  nodeCount: number;
  anomalyCount: number;
  x: number;
  y: number;
}

export interface ClusterTopologyEdge {
  id: string;
  sourceClusterId: string;
  destinationClusterId: string;
  isLoop: boolean;
  paths: NetworkPathSummary[];
  worstPath: NetworkPathSummary;
  dashed: boolean;
  anomalyCount: number;
  pathCount: number;
  x1: number;
  y1: number;
  cx: number;
  cy: number;
  x2: number;
  y2: number;
}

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

export interface NodeMatrixEntry {
  sourceIndex: number;
  destinationIndex: number;
  paths: NetworkPathSummary[];
}

export interface NodeMatrixGroup {
  clusterId: string;
  start: number;
  size: number;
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

const SEVERITY_ORDER = [
  "unreachable",
  "timeout",
  "degraded",
  "offline",
  "probe_unavailable",
  "probe_stale",
  "insufficient_samples",
  "queued",
  "unsupported",
  "unconfigured",
  "missing",
  "unknown",
  "healthy",
];

function comparePaths(
  left: NetworkPathSummary,
  right: NetworkPathSummary,
): number {
  return (
    Number(isAnomalousPath(right)) - Number(isAnomalousPath(left)) ||
    SEVERITY_ORDER.indexOf(classifyPathStatus(left, "en").key) -
      SEVERITY_ORDER.indexOf(classifyPathStatus(right, "en").key) ||
    left.pathId.localeCompare(right.pathId)
  );
}

// A map metric's readings over some paths: fresh business rates (up plus down), or probe p95 RTT or no-reply rate.
// null when the metric's overlay is off.
function metricValues(paths: NetworkPathSummary[], metric: NetworkMapMetric, overlays: OverlayLayers): number[] | null {
  if (metric === "rate") {
    if (!overlays.business) return null;
    return paths.flatMap(({ business }) =>
      business?.state === "fresh" && business.upBps != null && business.downBps != null
        ? [business.upBps + business.downBps]
        : [],
    );
  }
  if (!overlays.diagnostic) return null;
  return paths.flatMap(({ probe }) => {
    const value = metric === "loss" ? calculateNoReplyRate(probe) : probe?.rttP95Ms;
    return value == null ? [] : [value];
  });
}

const sum = (values: number[]) => values.reduce((total, value) => total + value, 0);

export function aggregateMetricLabel(
  paths: NetworkPathSummary[],
  metric: NetworkMapMetric,
  overlays: OverlayLayers,
): string {
  const values = metricValues(paths, metric, overlays);
  if (!values?.length) return "—";
  if (metric === "rate") return `${formatRateMbps(sum(values))} Mbps`;
  const worst = Math.max(...values);
  return metric === "rtt" ? formatRttMs(worst) : formatPercent(worst);
}

// Loops point away from the graph center, clear of the inter-cluster edges.
function loopControlPoint(node: ClusterTopologyNode, centerX: number, centerY: number): [number, number] {
  const dx = node.x - centerX;
  const dy = node.y - centerY;
  const length = Math.hypot(dx, dy);
  const [ux, uy] = length ? [dx / length, dy / length] : [0, -1];
  return [node.x + ux * 100, node.y + uy * 100];
}

// An inter-cluster edge bends to its left, so the two directions between a pair stay apart.
function edgeControlPoint(source: ClusterTopologyNode, destination: ClusterTopologyNode): [number, number] {
  const dx = destination.x - source.x;
  const dy = destination.y - source.y;
  const length = Math.hypot(dx, dy) || 1;
  return [(source.x + destination.x) / 2 - (dy / length) * 96, (source.y + destination.y) / 2 + (dx / length) * 96];
}

export function buildClusterTopology(
  clusters: NetworkClusterRef[],
  nodes: NetworkNodeRef[],
  paths: NetworkPathSummary[],
): {
  nodes: ClusterTopologyNode[];
  edges: ClusterTopologyEdge[];
  width: number;
  height: number;
} {
  // Clusters only seen through a node or path still get a vertex, named by their ID.
  const clusterMap = new Map(clusters.map((cluster) => [cluster.id, cluster]));
  const seen = [...nodes.map((node) => node.clusterId), ...paths.flatMap((path) => [path.source.clusterId, path.destination.clusterId])];
  for (const id of seen) if (!clusterMap.has(id)) clusterMap.set(id, { id, name: id });

  const list = Array.from(clusterMap.values()).sort((left, right) =>
    left.id.localeCompare(right.id),
  );
  const count = list.length;
  // Keep the ellipse tall enough that badges on opposite directions stay apart.
  const radiusX = Math.max(260, count * 34);
  const radiusY = Math.max(150, count * 26);
  // Margins leave room for self-loops drawn outward from the ellipse.
  const width = (radiusX + 170) * 2;
  const height = (radiusY + 140) * 2;
  const centerX = width / 2;
  const centerY = radiusY + 140;

  const positionedNodes: ClusterTopologyNode[] = list.map((cluster, index) => {
    const angle =
      count === 1 ? 0 : -Math.PI / 2 + (index * Math.PI * 2) / count;
    const x = count === 1 ? centerX : centerX + Math.cos(angle) * radiusX;
    const y = count === 1 ? centerY : centerY + Math.sin(angle) * radiusY;
    const relatedPaths = paths.filter(
      (item) =>
        item.source.clusterId === cluster.id ||
        item.destination.clusterId === cluster.id,
    );
    const nodeCount = nodes.filter(
      (node) => node.clusterId === cluster.id,
    ).length;
    const anomalyCount = relatedPaths.filter(isAnomalousPath).length;
    return {
      id: cluster.id,
      name: cluster.name || cluster.id,
      nodeCount,
      anomalyCount,
      x,
      y,
    };
  });

  const byId = new Map(positionedNodes.map((item) => [item.id, item]));
  const grouped = new Map<string, NetworkPathSummary[]>();
  for (const path of paths) {
    const key = JSON.stringify([path.source.clusterId, path.destination.clusterId]);
    grouped.set(key, [...(grouped.get(key) ?? []), path]);
  }

  const edges: ClusterTopologyEdge[] = [];
  for (const [key, group] of grouped.entries()) {
    const sorted = group.sort(comparePaths);
    const worstPath = sorted[0];
    const srcNode = byId.get(worstPath.source.clusterId);
    const dstNode = byId.get(worstPath.destination.clusterId);
    if (!srcNode || !dstNode) continue;
    const isLoop = srcNode.id === dstNode.id;
    const [cx, cy] = isLoop ? loopControlPoint(srcNode, centerX, centerY) : edgeControlPoint(srcNode, dstNode);
    edges.push({
      id: key,
      sourceClusterId: srcNode.id,
      destinationClusterId: dstNode.id,
      isLoop,
      paths: sorted,
      worstPath,
      dashed: sorted.every((item) => item.probe?.state !== "fresh"),
      anomalyCount: sorted.filter(isAnomalousPath).length,
      pathCount: sorted.length,
      x1: srcNode.x,
      y1: srcNode.y,
      cx,
      cy,
      x2: dstNode.x,
      y2: dstNode.y,
    });
  }

  edges.sort((left, right) => left.anomalyCount - right.anomalyCount);
  return { nodes: positionedNodes, edges, width, height };
}

/** Index the displayed paths by ordered endpoint pair. Keep parallel routes together. */
export function buildNodeMatrix(
  inventory: NetworkNodeRef[],
  paths: NetworkPathSummary[],
  scope: NetworkObservabilityScope,
) {
  const nodeById = new Map<string, NetworkNodeRef>();
  for (const node of inventory) {
    if (
      scope.node
        ? node.uid === scope.node
        : !scope.cluster || node.clusterId === scope.cluster
    ) {
      nodeById.set(node.uid, node);
    }
  }
  for (const path of paths) {
    nodeById.set(path.source.uid, path.source);
    nodeById.set(path.destination.uid, path.destination);
  }

  // The scoped cluster and node lead so a drill-down starts at its own rows.
  const focusCluster =
    scope.cluster ||
    inventory.find((node) => node.uid === scope.node)?.clusterId;
  const nodes = [...nodeById.values()].sort(
    (left, right) =>
      Number(right.clusterId === focusCluster) -
        Number(left.clusterId === focusCluster) ||
      left.clusterId.localeCompare(right.clusterId) ||
      Number(right.uid === scope.node) - Number(left.uid === scope.node) ||
      left.name.localeCompare(right.name) ||
      left.uid.localeCompare(right.uid),
  );
  const groups: NodeMatrixGroup[] = [];
  const nodeIndex = new Map<string, number>();
  for (const [index, node] of nodes.entries()) {
    nodeIndex.set(node.uid, index);
    const group = groups.at(-1);
    if (group?.clusterId === node.clusterId) group.size++;
    else groups.push({ clusterId: node.clusterId, start: index, size: 1 });
  }
  const byPair = new Map<number, NodeMatrixEntry>();
  for (const path of paths) {
    const sourceIndex = nodeIndex.get(path.source.uid);
    const destinationIndex = nodeIndex.get(path.destination.uid);
    if (sourceIndex === undefined || destinationIndex === undefined) continue;
    const index = sourceIndex * nodes.length + destinationIndex;
    const entry = byPair.get(index);
    if (entry) entry.paths.push(path);
    else byPair.set(index, { sourceIndex, destinationIndex, paths: [path] });
  }
  const entries = [...byPair.values()].sort(
    (left, right) =>
      left.sourceIndex - right.sourceIndex ||
      left.destinationIndex - right.destinationIndex,
  );
  for (const entry of entries) entry.paths.sort(comparePaths);
  return { nodes, groups, entries };
}

/** Missing readings stay empty. The scale is shared by all cells and snapshots. */
export function matrixMetricIntensity(
  paths: NetworkPathSummary[],
  metric: NetworkMapMetric,
  overlays: OverlayLayers,
): number | null {
  const values = metricValues(paths, metric, overlays);
  if (!values?.length) return null;
  if (metric === "rate") return Math.min(1, sum(values) / 100_000_000);
  return Math.min(1, Math.max(...values) / (metric === "loss" ? 1 : 150));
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

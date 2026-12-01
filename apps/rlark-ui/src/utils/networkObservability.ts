import {
  ApiError,
  type NetworkBusinessSample,
  type NetworkClusterRef,
  type NetworkNodeRef,
  type NetworkObservabilityClient,
  type NetworkOverviewResponse,
  type NetworkPathSamplesResponse,
  type NetworkPathSummary,
  type NetworkPathsResponse,
  type NetworkPathsSort,
  type NetworkProbeSample,
  type NetworkSamplePoint,
  type NetworkSampleRangeSeconds,
  type NetworkSortOrder,
  type NetworkSourceState,
  type NetworkTransport,
} from "../api.js";
import type { NetworkObservabilityScope } from "./route.js";

export const POLL_INTERVAL_MS = 5000;
export const DEFAULT_PATHS_LIMIT = 50;

export type NetworkTone = "good" | "warn" | "bad" | "muted";
export type NetworkMapMetric = "rtt" | "rate" | "loss";
export type NetworkTrendMetric = "rtt" | "loss" | "up" | "down";
export type OverlayLayerName = "business" | "diagnostic";

export interface OverlayLayers {
  business: boolean;
  diagnostic: boolean;
}

export interface NetworkTableQuery {
  transport: NetworkTransport | "";
  state: string;
  source: string;
  destination: string;
  sort: NetworkPathsSort;
  order: NetworkSortOrder;
  cursor: string;
  limit: number;
}

export type NetworkErrorKind = "unavailable" | "stale_snapshot" | "error";

export interface NetworkObservabilityError {
  kind: NetworkErrorKind;
  status: number | null;
  message: string;
}

export interface StaleRefreshNotice {
  count: number;
  lastRefreshedAt: string | null;
}

export interface NetworkObservabilityState {
  scope: NetworkObservabilityScope;
  tableQuery: NetworkTableQuery;
  selectedPathId: string | null;
  rangeSeconds: NetworkSampleRangeSeconds;
  overlays: OverlayLayers;
  paused: boolean;
  hidden: boolean;
  disabled: boolean;
  loading: boolean;
  refreshing: boolean;
  overview: NetworkOverviewResponse | null;
  paths: NetworkPathsResponse | null;
  samples: NetworkPathSamplesResponse | null;
  error: NetworkObservabilityError | null;
  staleRefresh: StaleRefreshNotice;
  lastUpdatedAt: string | null;
}

export interface PathStatusInfo {
  key: string;
  label: string;
  tone: NetworkTone;
  hint: string;
}

export interface ClusterTopologyNode {
  id: string;
  name: string;
  nodeCount: number;
  anomalyCount: number;
  tone: NetworkTone;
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
  tone: NetworkTone;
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

export interface NodeTopologyNode {
  uid: string;
  name: string;
  clusterId: string;
  online: boolean | null;
  tone: NetworkTone;
  x: number;
  y: number;
}

export interface NodeTopologyEdge {
  id: string;
  path: NetworkPathSummary;
  tone: NetworkTone;
  dashed: boolean;
  x1: number;
  y1: number;
  cx: number;
  cy: number;
  x2: number;
  y2: number;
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

export interface VisibilityTarget {
  readonly hidden: boolean;
  addEventListener: (type: "visibilitychange", listener: () => void) => void;
  removeEventListener: (type: "visibilitychange", listener: () => void) => void;
}

export interface TimerAdapter {
  setTimeout: (
    callback: () => void,
    delayMs: number,
  ) => ReturnType<typeof setTimeout>;
  clearTimeout: (handle: ReturnType<typeof setTimeout>) => void;
}

export interface NetworkObservabilityControllerOptions {
  api: NetworkObservabilityClient;
  initialScope?: Partial<NetworkObservabilityScope>;
  pollIntervalMs?: number;
  visibilityTarget?: VisibilityTarget | null;
  timers?: TimerAdapter;
  onDisabled?: () => void;
}

export interface NetworkObservabilityController {
  getState: () => NetworkObservabilityState;
  subscribe: (
    listener: (state: NetworkObservabilityState) => void,
  ) => () => void;
  start: () => void;
  stop: () => void;
  dispose: () => void;
  refreshNow: () => Promise<void>;
  retryAfterDisabled: () => Promise<void>;
  setScope: (next: Partial<NetworkObservabilityScope>) => Promise<void>;
  setTableQuery: (next: Partial<NetworkTableQuery>) => Promise<void>;
  selectPath: (pathId: string | null) => Promise<void>;
  setRangeSeconds: (rangeSeconds: NetworkSampleRangeSeconds) => Promise<void>;
  setPaused: (paused: boolean) => void;
  toggleOverlay: (layer: OverlayLayerName) => void;
}

const DEFAULT_TABLE_QUERY: NetworkTableQuery = {
  transport: "",
  state: "",
  source: "",
  destination: "",
  sort: "state",
  order: "asc",
  cursor: "",
  limit: DEFAULT_PATHS_LIMIT,
};

const SEVERITY_ORDER: Record<string, number> = {
  timeout: 0,
  degraded: 1,
  offline: 2,
  probe_unavailable: 3,
  business_unavailable: 4,
  probe_stale: 5,
  business_stale: 6,
  insufficient_samples: 7,
  queued: 8,
  unsupported: 9,
  unconfigured: 10,
  missing: 11,
  unknown: 12,
  healthy: 13,
};

export function toggleOverlayLayer(
  layers: OverlayLayers,
  layer: OverlayLayerName,
): OverlayLayers {
  return {
    business: layer === "business" ? !layers.business : layers.business,
    diagnostic: layer === "diagnostic" ? !layers.diagnostic : layers.diagnostic,
  };
}

export function calculateTimeoutRate(
  probe: NetworkProbeSample | null | undefined,
): number | null {
  if (!probe || probe.settledCount <= 0) return null;
  return probe.timeoutCount / probe.settledCount;
}

export function isAnomalousPath(path: NetworkPathSummary): boolean {
  return (
    path.probe?.state === "fresh" &&
    (path.health.probeState === "degraded" ||
      path.health.probeState === "timeout")
  );
}

export function classifyPathStatus(
  path: NetworkPathSummary,
  lang: "zh" | "en",
): PathStatusInfo {
  const zh = lang === "zh";
  const probe = path.probe;
  const business = path.business;
  const probeState = path.health.probeState;

  if (path.health.sourceOnline === false) {
    return {
      key: "offline",
      label: zh ? "源节点离线" : "Source offline",
      tone: "muted",
      hint: zh ? "源节点心跳缺失" : "Source node heartbeat missing",
    };
  }
  if (path.health.destinationOnline === false) {
    return {
      key: "offline",
      label: zh ? "对端离线" : "Peer offline",
      tone: "muted",
      hint: zh ? "目的节点心跳缺失" : "Destination node heartbeat missing",
    };
  }
  if (probe?.state === "fresh" && probeState === "timeout") {
    return {
      key: "timeout",
      label: zh ? "超时" : "Timeout",
      tone: "bad",
      hint: zh ? "新鲜探测全部超时" : "Fresh probes timed out",
    };
  }
  if (probe?.state === "fresh" && probeState === "degraded") {
    return {
      key: "degraded",
      label: zh ? "降级" : "Degraded",
      tone: "warn",
      hint: zh
        ? "新鲜探测存在应答缺失或高时延"
        : "Fresh probes show timeouts or elevated latency",
    };
  }
  if (probe?.state === "fresh" && probeState === "healthy") {
    if (path.businessExpected && business?.state === "unavailable") {
      return {
        key: "business_unavailable",
        label: zh ? "业务不可用" : "Business unavailable",
        tone: "warn",
        hint: zh
          ? "探测正常，业务采集端不可用"
          : "Probe healthy; business collector unavailable",
      };
    }
    if (path.businessExpected && business?.state === "stale") {
      return {
        key: "business_stale",
        label: zh ? "业务过期" : "Business stale",
        tone: "muted",
        hint: zh
          ? "探测正常，业务读数为最后已知值"
          : "Probe healthy; business shows last known value",
      };
    }
    return {
      key: "healthy",
      label: zh ? "正常" : "Healthy",
      tone: "good",
      hint: zh ? "新鲜探测正常" : "Fresh probe healthy",
    };
  }
  if (probeState === "queued") {
    return {
      key: "queued",
      label: zh ? "排队中" : "Queued",
      tone: "muted",
      hint: zh ? "已进入探测队列" : "Waiting for probe execution",
    };
  }
  if (probeState === "insufficient_samples") {
    return {
      key: "insufficient_samples",
      label: zh ? "样本不足" : "Low samples",
      tone: "muted",
      hint: zh
        ? "成功样本量不足以计算分位"
        : "Not enough samples for percentiles",
    };
  }
  if (probeState === "unsupported" || probe?.state === "unsupported") {
    return {
      key: "unsupported",
      label: zh ? "不支持" : "Unsupported",
      tone: "muted",
      hint: zh
        ? "当前 Agent 或路径类型不支持"
        : "Unsupported by agent or route type",
    };
  }
  if (!path.probeConfigured || probeState === "unconfigured") {
    return {
      key: "unconfigured",
      label: zh ? "未配置探测" : "Unconfigured",
      tone: "muted",
      hint: zh ? "仅业务采集路径" : "Business-only path",
    };
  }
  if (probe?.state === "unavailable") {
    return {
      key: "probe_unavailable",
      label: zh ? "探测不可用" : "Probe unavailable",
      tone: "warn",
      hint: zh ? "诊断采集端不可用" : "Diagnostic collector unavailable",
    };
  }
  if (probe?.state === "stale") {
    return {
      key: "probe_stale",
      label: zh ? "探测过期" : "Probe stale",
      tone: "muted",
      hint: zh ? "保留最后已知探测读数" : "Retaining last known probe reading",
    };
  }
  if (path.businessExpected && business?.state === "unavailable") {
    return {
      key: "business_unavailable",
      label: zh ? "业务不可用" : "Business unavailable",
      tone: "warn",
      hint: zh ? "业务采集端不可用" : "Business collector unavailable",
    };
  }
  if (path.businessExpected && business?.state === "stale") {
    return {
      key: "business_stale",
      label: zh ? "业务过期" : "Business stale",
      tone: "muted",
      hint: zh
        ? "保留最后已知业务读数"
        : "Retaining last known business reading",
    };
  }
  if (!probe || probe.state === "missing") {
    return {
      key: "missing",
      label: zh ? "未测" : "Unmeasured",
      tone: "muted",
      hint: zh ? "尚无可用探测窗口" : "No probe window yet",
    };
  }
  return {
    key: "unknown",
    label: zh ? "未知" : "Unknown",
    tone: "muted",
    hint: zh ? "状态未知" : "Status unknown",
  };
}

export function describeSourceState(
  state: NetworkSourceState | null | undefined,
  lang: "zh" | "en",
): { label: string; tone: NetworkTone } {
  const zh = lang === "zh";
  switch (state) {
    case "fresh":
      return { label: zh ? "新鲜" : "Fresh", tone: "good" };
    case "stale":
      return { label: zh ? "过期" : "Stale", tone: "muted" };
    case "unavailable":
      return { label: zh ? "不可用" : "Unavailable", tone: "warn" };
    case "unsupported":
      return { label: zh ? "不支持" : "Unsupported", tone: "muted" };
    case "missing":
    default:
      return { label: zh ? "缺失" : "Missing", tone: "muted" };
  }
}

export function formatRateMbps(bps: number | null | undefined): string {
  if (bps == null || !Number.isFinite(bps)) return "—";
  const mbps = bps / 1_000_000;
  if (mbps === 0) return "0";
  if (mbps >= 100) return mbps.toFixed(0);
  if (mbps >= 10) return mbps.toFixed(1);
  return mbps.toFixed(2);
}

export function formatDirectionalRate(
  business: NetworkBusinessSample | null | undefined,
): string {
  if (!business || (business.upBps == null && business.downBps == null)) {
    return "—";
  }
  return `${formatRateMbps(business.upBps)} / ${formatRateMbps(business.downBps)} Mbps`;
}

export function formatRttMs(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms)) return "—";
  return `${ms >= 100 ? ms.toFixed(0) : ms.toFixed(1)} ms`;
}

export function formatTimeoutRate(
  probe: NetworkProbeSample | null | undefined,
  includeCount = false,
): string {
  const ratio = calculateTimeoutRate(probe);
  if (ratio == null || !probe) return "—";
  const percent = `${(ratio * 100).toFixed(ratio === 0 || ratio === 1 ? 0 : 1)}%`;
  return includeCount
    ? `${percent} (${probe.timeoutCount}/${probe.settledCount})`
    : percent;
}

export function formatUtcClock(iso: string | null | undefined): string {
  if (!iso) return "—";
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed)) return iso;
  return new Date(parsed).toISOString().slice(11, 19) + "Z";
}

export function formatWindowRange(
  sample:
    { windowStart: string | null; windowEnd: string | null } | null | undefined,
): string {
  if (!sample?.windowStart || !sample?.windowEnd) return "—";
  return `${formatUtcClock(sample.windowStart)} – ${formatUtcClock(sample.windowEnd)}`;
}

export function formatAge(
  updatedAt: string | null | undefined,
  serverTime: string | null | undefined,
  lang: "zh" | "en",
): string {
  if (!updatedAt) return "—";
  const updatedMs = Date.parse(updatedAt);
  const referenceMs = serverTime ? Date.parse(serverTime) : Date.now();
  if (!Number.isFinite(updatedMs) || !Number.isFinite(referenceMs)) return "—";
  const seconds = Math.max(0, Math.round((referenceMs - updatedMs) / 1000));
  if (lang === "zh") {
    if (seconds < 60) return `${seconds} 秒前`;
    const minutes = Math.floor(seconds / 60);
    const rem = seconds % 60;
    return rem > 0 ? `${minutes} 分 ${rem} 秒前` : `${minutes} 分钟前`;
  }
  if (seconds < 60) return `${seconds}s ago`;
  const minutes = Math.floor(seconds / 60);
  const rem = seconds % 60;
  return rem > 0 ? `${minutes}m ${rem}s ago` : `${minutes}m ago`;
}

function severityOf(path: NetworkPathSummary): number {
  return SEVERITY_ORDER[classifyPathStatus(path, "en").key] ?? 99;
}

function toneForPaths(paths: NetworkPathSummary[]): NetworkTone {
  if (paths.some((item) => classifyPathStatus(item, "en").tone === "bad")) {
    return "bad";
  }
  if (paths.some((item) => classifyPathStatus(item, "en").tone === "warn")) {
    return "warn";
  }
  if (
    paths.some(
      (item) =>
        item.health.sourceOnline === false ||
        item.health.destinationOnline === false ||
        item.probe?.state !== "fresh",
    )
  ) {
    return "muted";
  }
  return "good";
}

export function aggregateMetricLabel(
  paths: NetworkPathSummary[],
  metric: NetworkMapMetric,
  overlays: OverlayLayers,
): string {
  if (metric === "rate") {
    if (!overlays.business) return "—";
    const valid = paths.filter(
      (item) =>
        item.business?.state === "fresh" &&
        item.business.upBps != null &&
        item.business.downBps != null,
    );
    if (valid.length === 0) return "—";
    const totalBps = valid.reduce(
      (sum, item) =>
        sum + (item.business?.upBps ?? 0) + (item.business?.downBps ?? 0),
      0,
    );
    return `${formatRateMbps(totalBps)} Mbps`;
  }
  if (!overlays.diagnostic) return "—";
  if (metric === "rtt") {
    const values = paths
      .map((item) => item.probe?.rttP95Ms)
      .filter((value): value is number => value != null);
    if (values.length === 0) return "—";
    return formatRttMs(Math.max(...values));
  }
  const ratios = paths
    .map((item) => calculateTimeoutRate(item.probe))
    .filter((value): value is number => value != null);
  if (ratios.length === 0) return "—";
  const worst = Math.max(...ratios);
  return `${(worst * 100).toFixed(worst === 0 || worst === 1 ? 0 : 1)}%`;
}

export function buildClusterTopology(
  clusters: NetworkClusterRef[],
  nodes: NetworkNodeRef[],
  paths: NetworkPathSummary[],
  width = 880,
  height = 300,
): { nodes: ClusterTopologyNode[]; edges: ClusterTopologyEdge[] } {
  const clusterMap = new Map<string, NetworkClusterRef>();
  for (const cluster of clusters) {
    clusterMap.set(cluster.id, cluster);
  }
  for (const node of nodes) {
    if (!clusterMap.has(node.clusterId)) {
      clusterMap.set(node.clusterId, {
        id: node.clusterId,
        name: node.clusterId,
      });
    }
  }
  for (const path of paths) {
    if (!clusterMap.has(path.source.clusterId)) {
      clusterMap.set(path.source.clusterId, {
        id: path.source.clusterId,
        name: path.source.clusterId,
      });
    }
    if (!clusterMap.has(path.destination.clusterId)) {
      clusterMap.set(path.destination.clusterId, {
        id: path.destination.clusterId,
        name: path.destination.clusterId,
      });
    }
  }

  const list = Array.from(clusterMap.values());
  const count = Math.max(list.length, 1);
  const centerX = width / 2;
  const centerY = height / 2;
  const radiusX = Math.min(width * 0.34, 290);
  const radiusY = Math.min(height * 0.31, 96);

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
      tone: relatedPaths.length > 0 ? toneForPaths(relatedPaths) : "muted",
      x,
      y,
    };
  });

  const byId = new Map(positionedNodes.map((item) => [item.id, item]));
  const grouped = new Map<string, NetworkPathSummary[]>();
  for (const path of paths) {
    const key = `${path.source.clusterId}->${path.destination.clusterId}`;
    const bucket = grouped.get(key) ?? [];
    bucket.push(path);
    grouped.set(key, bucket);
  }

  const edges: ClusterTopologyEdge[] = [];
  for (const [key, group] of grouped.entries()) {
    const sorted = [...group].sort(
      (left, right) =>
        severityOf(left) - severityOf(right) ||
        left.pathId.localeCompare(right.pathId),
    );
    const worstPath = sorted[0];
    const srcNode = byId.get(worstPath.source.clusterId);
    const dstNode = byId.get(worstPath.destination.clusterId);
    if (!srcNode || !dstNode) continue;

    const isLoop = srcNode.id === dstNode.id;
    let cx: number;
    let cy: number;
    if (isLoop) {
      cx = srcNode.x + 64;
      cy = srcNode.y - 68;
    } else {
      const midX = (srcNode.x + dstNode.x) / 2;
      const midY = (srcNode.y + dstNode.y) / 2;
      const dx = dstNode.x - srcNode.x;
      const dy = dstNode.y - srcNode.y;
      const length = Math.hypot(dx, dy) || 1;
      const offset = 34;
      cx = midX - (dy / length) * offset;
      cy = midY + (dx / length) * offset;
    }

    const tone = toneForPaths(sorted);
    const dashed = sorted.every((item) => item.probe?.state !== "fresh");
    edges.push({
      id: key,
      sourceClusterId: srcNode.id,
      destinationClusterId: dstNode.id,
      isLoop,
      paths: sorted,
      worstPath,
      tone,
      dashed,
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

  return { nodes: positionedNodes, edges };
}

export function buildNodeTopology(
  nodes: NetworkNodeRef[],
  paths: NetworkPathSummary[],
  width = 880,
  height = 300,
): { nodes: NodeTopologyNode[]; edges: NodeTopologyEdge[] } {
  const nodeMap = new Map<string, NetworkNodeRef>();
  for (const path of paths) {
    nodeMap.set(path.source.uid, path.source);
    nodeMap.set(path.destination.uid, path.destination);
  }
  if (nodeMap.size === 0) {
    for (const node of nodes.slice(0, 12)) {
      nodeMap.set(node.uid, node);
    }
  }

  const list = Array.from(nodeMap.values()).sort(
    (left, right) =>
      left.clusterId.localeCompare(right.clusterId) ||
      left.name.localeCompare(right.name),
  );
  const count = Math.max(list.length, 1);
  const centerX = width / 2;
  const centerY = height / 2;
  const radiusX = Math.min(width * 0.37, 320);
  const radiusY = Math.min(height * 0.35, 108);

  const positionedNodes: NodeTopologyNode[] = list.map((node, index) => {
    const angle =
      count === 1 ? 0 : -Math.PI / 2 + (index * Math.PI * 2) / count;
    const related = paths.filter(
      (item) =>
        item.source.uid === node.uid || item.destination.uid === node.uid,
    );
    let online: boolean | null = null;
    for (const item of related) {
      if (item.source.uid === node.uid && item.health.sourceOnline !== null) {
        online = item.health.sourceOnline;
        if (online === false) break;
      }
      if (
        item.destination.uid === node.uid &&
        item.health.destinationOnline !== null
      ) {
        online = item.health.destinationOnline;
        if (online === false) break;
      }
    }
    return {
      uid: node.uid,
      name: node.name,
      clusterId: node.clusterId,
      online,
      tone:
        online === false
          ? "muted"
          : related.length > 0
            ? toneForPaths(related)
            : "muted",
      x: count === 1 ? centerX : centerX + Math.cos(angle) * radiusX,
      y: count === 1 ? centerY : centerY + Math.sin(angle) * radiusY,
    };
  });

  const byUid = new Map(positionedNodes.map((item) => [item.uid, item]));
  const edges: NodeTopologyEdge[] = [];
  for (const path of paths) {
    const src = byUid.get(path.source.uid);
    const dst = byUid.get(path.destination.uid);
    if (!src || !dst) continue;
    const midX = (src.x + dst.x) / 2;
    const midY = (src.y + dst.y) / 2;
    const dx = dst.x - src.x;
    const dy = dst.y - src.y;
    const length = Math.hypot(dx, dy) || 1;
    const offset = 26;
    const status = classifyPathStatus(path, "en");
    edges.push({
      id: path.pathId,
      path,
      tone: status.tone,
      dashed: path.probe?.state !== "fresh",
      x1: src.x,
      y1: src.y,
      cx: midX - (dy / length) * offset,
      cy: midY + (dx / length) * offset,
      x2: dst.x,
      y2: dst.y,
    });
  }

  return { nodes: positionedNodes, edges };
}

export function extractTrendSeries(
  points: NetworkSamplePoint[],
  metric: NetworkTrendMetric,
): TrendSeries {
  const mapped: TrendSeriesPoint[] = points.map((point) => {
    if (metric === "rtt") {
      const probe = point.probe;
      return {
        windowStart: point.windowStart,
        windowEnd: point.windowEnd,
        value: probe?.rttP95Ms ?? null,
        stale: probe?.state === "stale",
        sourceState: probe?.state ?? null,
      };
    }
    if (metric === "loss") {
      const probe = point.probe;
      const ratio = calculateTimeoutRate(probe);
      return {
        windowStart: point.windowStart,
        windowEnd: point.windowEnd,
        value: ratio == null ? null : Number((ratio * 100).toFixed(2)),
        stale: probe?.state === "stale",
        sourceState: probe?.state ?? null,
      };
    }
    const business = point.business;
    const rawBps = metric === "up" ? business?.upBps : business?.downBps;
    return {
      windowStart: point.windowStart,
      windowEnd: point.windowEnd,
      value: rawBps == null ? null : Number((rawBps / 1_000_000).toFixed(3)),
      stale: business?.state === "stale",
      sourceState: business?.state ?? null,
    };
  });

  const numericValues = mapped
    .map((item) => item.value)
    .filter(
      (value): value is number => value != null && Number.isFinite(value),
    );
  const staleCount = mapped.filter((item) => item.stale).length;
  const missingCount = mapped.filter((item) => item.value == null).length;
  const rawMax = numericValues.length > 0 ? Math.max(...numericValues) : null;
  const maxValue =
    rawMax == null
      ? null
      : metric === "loss"
        ? Math.min(100, Math.max(1, rawMax * 1.25))
        : rawMax === 0
          ? 1
          : rawMax * 1.25;

  return {
    points: mapped,
    maxValue,
    hasValues: numericValues.length > 0,
    staleCount,
    missingCount,
  };
}

function isAbortError(error: unknown, signal: AbortSignal): boolean {
  if (signal.aborted) return true;
  return error instanceof Error && error.name === "AbortError";
}

function isStatusError(error: unknown, status: number): boolean {
  return error instanceof ApiError && error.status === status;
}

function toObservabilityError(error: unknown): NetworkObservabilityError {
  if (error instanceof ApiError) {
    if (error.status === 503) {
      return {
        kind: "unavailable",
        status: 503,
        message: error.message || "Service temporarily unavailable",
      };
    }
    if (error.status === 409) {
      return {
        kind: "stale_snapshot",
        status: 409,
        message: error.message || "Snapshot expired",
      };
    }
    return {
      kind: "error",
      status: error.status,
      message: error.message || `Request failed (${error.status})`,
    };
  }
  return {
    kind: "error",
    status: null,
    message: error instanceof Error ? error.message : String(error),
  };
}

function pickSelectedPathId(
  currentSelected: string | null,
  paths: NetworkPathsResponse | null,
  overview: NetworkOverviewResponse | null,
): string | null {
  const allIds = new Set<string>();
  for (const item of paths?.items ?? []) allIds.add(item.pathId);
  for (const item of overview?.paths ?? []) allIds.add(item.pathId);
  if (currentSelected && allIds.has(currentSelected)) return currentSelected;
  if (paths && paths.items.length > 0) return paths.items[0].pathId;
  if (overview && overview.paths.length > 0) return overview.paths[0].pathId;
  return null;
}

export function createNetworkObservabilityController(
  options: NetworkObservabilityControllerOptions,
): NetworkObservabilityController {
  const {
    api,
    pollIntervalMs = POLL_INTERVAL_MS,
    visibilityTarget = typeof document !== "undefined" ? document : null,
    timers = {
      setTimeout: (callback, delay) => setTimeout(callback, delay),
      clearTimeout: (handle) => clearTimeout(handle),
    },
    onDisabled,
  } = options;

  let state: NetworkObservabilityState = {
    scope: {
      cluster: (options.initialScope?.cluster ?? "").trim(),
      node: (options.initialScope?.node ?? "").trim(),
    },
    tableQuery: { ...DEFAULT_TABLE_QUERY },
    selectedPathId: null,
    rangeSeconds: 300,
    overlays: { business: true, diagnostic: true },
    paused: false,
    hidden: Boolean(visibilityTarget?.hidden),
    disabled: false,
    loading: false,
    refreshing: false,
    overview: null,
    paths: null,
    samples: null,
    error: null,
    staleRefresh: { count: 0, lastRefreshedAt: null },
    lastUpdatedAt: null,
  };

  const listeners = new Set<(next: NetworkObservabilityState) => void>();
  let disposed = false;
  let started = false;
  let activeAbort: AbortController | null = null;
  let pollTimer: ReturnType<typeof setTimeout> | null = null;
  let requestSeq = 0;

  function emit() {
    for (const listener of listeners) {
      listener(state);
    }
  }

  function updateState(partial: Partial<NetworkObservabilityState>) {
    state = { ...state, ...partial };
    emit();
  }

  function clearPollTimer() {
    if (pollTimer !== null) {
      timers.clearTimeout(pollTimer);
      pollTimer = null;
    }
  }

  function abortInFlight() {
    if (activeAbort) {
      activeAbort.abort();
      activeAbort = null;
    }
  }

  function canSchedulePoll(): boolean {
    return (
      started && !disposed && !state.disabled && !state.paused && !state.hidden
    );
  }

  function scheduleNextPoll() {
    clearPollTimer();
    if (!canSchedulePoll()) return;
    pollTimer = timers.setTimeout(() => {
      pollTimer = null;
      if (canSchedulePoll()) {
        void runCycle({ fetchOverview: true });
      }
    }, pollIntervalMs);
  }

  async function fetchSnapshotChildren(
    overview: NetworkOverviewResponse,
    signal: AbortSignal,
  ): Promise<{
    paths: NetworkPathsResponse;
    selectedPathId: string | null;
    samples: NetworkPathSamplesResponse | null;
  }> {
    const paths = await api.getPaths(
      {
        snapshotId: overview.snapshotId,
        cluster: state.scope.cluster || undefined,
        node: state.scope.node || undefined,
        cursor: state.tableQuery.cursor || undefined,
        limit: state.tableQuery.limit,
        transport: state.tableQuery.transport || undefined,
        state: state.tableQuery.state || undefined,
        source: state.tableQuery.source || undefined,
        destination: state.tableQuery.destination || undefined,
        sort: state.tableQuery.sort,
        order: state.tableQuery.order,
      },
      { signal },
    );
    const selectedPathId = pickSelectedPathId(
      state.selectedPathId,
      paths,
      overview,
    );
    let samples: NetworkPathSamplesResponse | null = null;
    if (selectedPathId) {
      samples = await api.getPathSamples(
        selectedPathId,
        {
          snapshotId: overview.snapshotId,
          rangeSeconds: state.rangeSeconds,
        },
        { signal },
      );
    }
    return { paths, selectedPathId, samples };
  }

  async function runCycle(cycleOptions: {
    fetchOverview: boolean;
    samplesOnly?: boolean;
  }): Promise<void> {
    if (disposed || state.disabled) return;
    clearPollTimer();
    abortInFlight();

    const seq = ++requestSeq;
    const controller = new AbortController();
    activeAbort = controller;
    const { signal } = controller;
    const hasGoodData = state.overview !== null;

    updateState({
      loading: !hasGoodData,
      refreshing: hasGoodData,
    });

    try {
      let currentOverview = state.overview;
      let staleRefresh = state.staleRefresh;

      if (cycleOptions.fetchOverview || !currentOverview) {
        currentOverview = await api.getOverview(
          {
            cluster: state.scope.cluster || undefined,
            node: state.scope.node || undefined,
          },
          { signal },
        );
      }

      if (cycleOptions.samplesOnly && state.selectedPathId && currentOverview) {
        try {
          const samples = await api.getPathSamples(
            state.selectedPathId,
            {
              snapshotId: currentOverview.snapshotId,
              rangeSeconds: state.rangeSeconds,
            },
            { signal },
          );
          if (seq !== requestSeq || disposed || signal.aborted) return;
          updateState({
            loading: false,
            refreshing: false,
            samples,
            error: null,
          });
          return;
        } catch (error) {
          if (isStatusError(error, 409)) {
            const refreshedOverview = await api.getOverview(
              {
                cluster: state.scope.cluster || undefined,
                node: state.scope.node || undefined,
              },
              { signal },
            );
            staleRefresh = {
              count: staleRefresh.count + 1,
              lastRefreshedAt: refreshedOverview.serverTime,
            };
            const children = await fetchSnapshotChildren(
              refreshedOverview,
              signal,
            );
            if (seq !== requestSeq || disposed || signal.aborted) return;
            updateState({
              loading: false,
              refreshing: false,
              overview: refreshedOverview,
              paths: children.paths,
              selectedPathId: children.selectedPathId,
              samples: children.samples,
              staleRefresh,
              lastUpdatedAt: refreshedOverview.serverTime,
              error: null,
            });
            return;
          }
          throw error;
        }
      }

      let children;
      try {
        children = await fetchSnapshotChildren(currentOverview, signal);
      } catch (error) {
        if (isStatusError(error, 409)) {
          const refreshedOverview = await api.getOverview(
            {
              cluster: state.scope.cluster || undefined,
              node: state.scope.node || undefined,
            },
            { signal },
          );
          currentOverview = refreshedOverview;
          staleRefresh = {
            count: staleRefresh.count + 1,
            lastRefreshedAt: refreshedOverview.serverTime,
          };
          children = await fetchSnapshotChildren(refreshedOverview, signal);
        } else {
          throw error;
        }
      }

      if (seq !== requestSeq || disposed || signal.aborted) return;

      updateState({
        loading: false,
        refreshing: false,
        overview: currentOverview,
        paths: children.paths,
        selectedPathId: children.selectedPathId,
        samples: children.samples,
        staleRefresh,
        lastUpdatedAt: currentOverview.serverTime,
        error: null,
      });
    } catch (error) {
      if (seq !== requestSeq || disposed || isAbortError(error, signal)) {
        return;
      }
      if (isStatusError(error, 404)) {
        clearPollTimer();
        updateState({
          loading: false,
          refreshing: false,
          disabled: true,
          error: null,
        });
        onDisabled?.();
        return;
      }
      updateState({
        loading: false,
        refreshing: false,
        error: toObservabilityError(error),
      });
    } finally {
      if (activeAbort === controller) {
        activeAbort = null;
      }
      if (seq === requestSeq && !disposed && !state.disabled) {
        scheduleNextPoll();
      }
    }
  }

  function handleVisibilityChange() {
    if (disposed || !visibilityTarget) return;
    const nowHidden = Boolean(visibilityTarget.hidden);
    if (nowHidden === state.hidden) return;
    updateState({ hidden: nowHidden });
    if (nowHidden) {
      clearPollTimer();
      abortInFlight();
      if (state.refreshing || state.loading) {
        updateState({ loading: false, refreshing: false });
      }
    } else if (canSchedulePoll()) {
      void runCycle({ fetchOverview: true });
    }
  }

  function stop() {
    if (!started) return;
    started = false;
    requestSeq += 1;
    clearPollTimer();
    abortInFlight();
    visibilityTarget?.removeEventListener(
      "visibilitychange",
      handleVisibilityChange,
    );
  }

  return {
    getState: () => state,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    start: () => {
      if (started || disposed) return;
      started = true;
      visibilityTarget?.addEventListener(
        "visibilitychange",
        handleVisibilityChange,
      );
      if (!state.hidden && !state.paused && !state.disabled) {
        void runCycle({ fetchOverview: true });
      }
    },
    stop,
    dispose: () => {
      if (disposed) return;
      stop();
      disposed = true;
      listeners.clear();
    },
    refreshNow: async () => {
      if (disposed || state.disabled) return;
      await runCycle({ fetchOverview: true });
    },
    retryAfterDisabled: async () => {
      if (disposed) return;
      updateState({ disabled: false, error: null });
      await runCycle({ fetchOverview: true });
    },
    setScope: async (next) => {
      const nextScope: NetworkObservabilityScope = {
        cluster:
          next.cluster !== undefined
            ? next.cluster.trim()
            : state.scope.cluster,
        node: next.node !== undefined ? next.node.trim() : state.scope.node,
      };
      updateState({
        scope: nextScope,
        tableQuery: { ...state.tableQuery, cursor: "" },
      });
      await runCycle({ fetchOverview: true });
    },
    setTableQuery: async (next) => {
      const resetCursor =
        next.cursor === undefined &&
        (next.transport !== undefined ||
          next.state !== undefined ||
          next.source !== undefined ||
          next.destination !== undefined ||
          next.sort !== undefined ||
          next.order !== undefined ||
          next.limit !== undefined);
      updateState({
        tableQuery: {
          ...state.tableQuery,
          ...next,
          cursor: resetCursor ? "" : (next.cursor ?? state.tableQuery.cursor),
        },
      });
      await runCycle({ fetchOverview: state.overview === null });
    },
    selectPath: async (pathId) => {
      updateState({ selectedPathId: pathId });
      if (!pathId) {
        updateState({ samples: null });
        return;
      }
      await runCycle({
        fetchOverview: state.overview === null,
        samplesOnly: state.overview !== null,
      });
    },
    setRangeSeconds: async (rangeSeconds) => {
      updateState({ rangeSeconds });
      if (!state.selectedPathId) return;
      await runCycle({
        fetchOverview: state.overview === null,
        samplesOnly: state.overview !== null,
      });
    },
    setPaused: (paused) => {
      if (paused === state.paused) return;
      updateState({ paused });
      if (paused) {
        clearPollTimer();
        abortInFlight();
        if (state.refreshing || state.loading) {
          updateState({ loading: false, refreshing: false });
        }
      } else if (canSchedulePoll()) {
        void runCycle({ fetchOverview: true });
      }
    },
    toggleOverlay: (layer) => {
      updateState({
        overlays: toggleOverlayLayer(state.overlays, layer),
      });
    },
  };
}

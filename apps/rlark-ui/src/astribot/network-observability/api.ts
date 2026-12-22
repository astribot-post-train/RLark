import { requestJson, withQuery } from "../../api.js";

export type NetworkTransport = "direct_tcp" | "ssh_relay";

export type NetworkProbeState =
  | "unconfigured"
  | "queued"
  | "unsupported"
  | "insufficient_samples"
  | "healthy"
  | "degraded"
  | "timeout"
  | "unreachable"
  | "unknown";

export type NetworkHealthReason =
  | "timeout"
  | "dial_failed"
  | "disconnected"
  | "sidecar_unconfirmed"
  | "target_unavailable"
  | "route_mismatch"
  | "target_busy"
  | "exchange_failed"
  | "high_rtt"
  | "no_reply_rate"
  | "insufficient_samples";

export type NetworkSourceState =
  "fresh" | "stale" | "missing" | "unavailable" | "unsupported";

export type NetworkPathsSort =
  "state" | "upBps" | "timeoutRate" | "noReplyRate" | "rttP95Ms" | "updatedAt";

export type NetworkSortOrder = "asc" | "desc";

export type NetworkSampleRangeSeconds = 300 | 900;

export interface NetworkClusterRef {
  id: string;
  name: string;
}

export interface NetworkNodeRef {
  name: string;
  uid: string;
  clusterId: string;
}

export interface NetworkPathHealth {
  sourceOnline: boolean | null;
  destinationOnline: boolean | null;
  probeState: NetworkProbeState;
  reason: NetworkHealthReason | null;
}

export interface NetworkBusinessSample {
  windowStart: string | null;
  windowEnd: string | null;
  lastUpdatedAt: string | null;
  state: NetworkSourceState;
  upBps: number | null;
  downBps: number | null;
}

export interface NetworkProbeSample {
  windowStart: string | null;
  windowEnd: string | null;
  lastUpdatedAt: string | null;
  state: NetworkSourceState;
  settledCount: number;
  timeoutCount: number;
  disconnectCount?: number;
  successCount: number;
  rttP50Ms: number | null;
  rttP95Ms: number | null;
  connectP50Ms: number | null;
  connectP95Ms: number | null;
}

export interface NetworkPathSummary {
  pathId: string;
  source: NetworkNodeRef;
  destination: NetworkNodeRef;
  transport: NetworkTransport;
  probeConfigured: boolean;
  businessExpected: boolean;
  health: NetworkPathHealth;
  business: NetworkBusinessSample | null;
  probe: NetworkProbeSample | null;
}

export interface NetworkCoverage {
  registeredNodes: number;
  configuredProbes: number;
  freshProbes: number;
  expectedBusinessPaths: number;
  freshBusinessPaths: number;
  anomalies: number;
  probeUpdatedAt: string | null;
  businessUpdatedAt: string | null;
  businessRateBps: number | null;
}

export interface NetworkOverviewResponse {
  version: string;
  snapshotId: string;
  serverTime: string;
  clusters: NetworkClusterRef[];
  nodes: NetworkNodeRef[];
  paths: NetworkPathSummary[];
  coverage: NetworkCoverage;
  topologyTruncated: boolean;
}

export interface NetworkPathsParams {
  snapshotId: string;
  cluster?: string;
  node?: string;
  cursor?: string;
  limit?: number;
  transport?: NetworkTransport | "";
  state?: NetworkProbeState | "";
  source?: string;
  destination?: string;
  sort?: NetworkPathsSort;
  order?: NetworkSortOrder;
}

export interface NetworkPathsResponse {
  snapshotId: string;
  items: NetworkPathSummary[];
  nextCursor: string | null;
  total: number;
}

export interface NetworkSamplePoint {
  windowStart: string;
  windowEnd: string;
  business: NetworkBusinessSample | null;
  probe: NetworkProbeSample | null;
}

export interface NetworkPathSamplesResponse {
  snapshotId: string;
  pathId: string;
  points: NetworkSamplePoint[];
}

export interface NetworkObservabilityClient {
  getOverview: (
    params?: { cluster?: string; node?: string },
    options?: { signal?: AbortSignal },
  ) => Promise<NetworkOverviewResponse>;
  getPaths: (
    params: NetworkPathsParams,
    options?: { signal?: AbortSignal },
  ) => Promise<NetworkPathsResponse>;
  getPathSamples: (
    pathId: string,
    params: { snapshotId: string; rangeSeconds: NetworkSampleRangeSeconds },
    options?: { signal?: AbortSignal },
  ) => Promise<NetworkPathSamplesResponse>;
}

export const networkObservabilityApi: NetworkObservabilityClient = {
  getOverview: (params = {}, options = {}) =>
    requestJson<NetworkOverviewResponse>(
      withQuery("/api/v1/network/overview", { ...params }),
      { signal: options.signal },
    ),
  getPaths: (params, options = {}) =>
    requestJson<NetworkPathsResponse>(
      withQuery("/api/v1/network/paths", { ...params }),
      { signal: options.signal },
    ),
  getPathSamples: (pathId, params, options = {}) =>
    requestJson<NetworkPathSamplesResponse>(
      withQuery(`/api/v1/network/paths/${encodeURIComponent(pathId)}/samples`, { ...params }),
      { signal: options.signal },
    ),
};

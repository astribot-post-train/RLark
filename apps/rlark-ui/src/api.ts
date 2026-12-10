import { withWebBase } from "./astribot/lib/webBase.js";

export const AUTH_TOKEN_KEY = "rlark-auth-token";
export const AUTH_ROLE_KEY = "rlark-auth-role";
export const UNAUTHORIZED_EVENT = "rlark:unauthorized";
export const LANGUAGE_KEY = "rlark-language";

export type AuthRole = "admin" | "user";

export interface LoginResponse {
  ok: boolean;
  role: AuthRole;
  token: string;
  expiresAt: string;
}

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
    public body?: unknown,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

export function storeAuthSession(token: string, role: AuthRole) {
  sessionStorage.setItem(AUTH_TOKEN_KEY, token);
  sessionStorage.setItem(AUTH_ROLE_KEY, role);
}

export function clearAuthSession() {
  sessionStorage.removeItem(AUTH_TOKEN_KEY);
  sessionStorage.removeItem(AUTH_ROLE_KEY);
  sessionStorage.removeItem("rlark-user-auth");
  sessionStorage.removeItem("rlark-user-name");
  sessionStorage.removeItem("rlark-admin-auth");
  sessionStorage.removeItem("rlark-admin-user-name");
}

export function hasAuthSession(role?: AuthRole) {
  const token = sessionStorage.getItem(AUTH_TOKEN_KEY);
  const storedRole = sessionStorage.getItem(AUTH_ROLE_KEY);
  return Boolean(token && (!role || storedRole === role));
}

// The Gateway renders human-readable messages in the caller's language, so
// every request advertises the console's active UI language. The stored value is
// the same one the language switcher writes.
function currentLanguage(): "zh" | "en" {
  try {
    const raw = localStorage.getItem(LANGUAGE_KEY);
    return raw && (JSON.parse(raw) as string) === "en" ? "en" : "zh";
  } catch {
    return "zh";
  }
}

function withBase(input: RequestInfo | URL): RequestInfo | URL {
  return typeof input === "string" ? withWebBase(input) : input;
}

async function authenticatedFetch(
  input: RequestInfo | URL,
  init: RequestInit = {},
) {
  const headers = new Headers(init.headers);
  const token = sessionStorage.getItem(AUTH_TOKEN_KEY);
  if (token && !headers.has("Authorization")) {
    headers.set("Authorization", `Bearer ${token}`);
  }
  if (!headers.has("Accept-Language")) {
    headers.set("Accept-Language", currentLanguage());
  }

  const response = await fetch(withBase(input), { ...init, headers });
  // A 401 answers the token this request carried. If the stored token has been
  // replaced while the request was in flight, the console has a newer session
  // than the response knows about, so that verdict is stale and is ignored.
  if (
    response.status === 401 &&
    sessionStorage.getItem(AUTH_TOKEN_KEY) === token
  ) {
    clearAuthSession();
    window.dispatchEvent(new Event(UNAUTHORIZED_EVENT));
  }
  return response;
}

// Reads the human-readable detail out of an error body. The Gateway returns
// `message` in its canonical error response; `error` is the legacy form that
// some handlers still emit.
export function errorMessage(body: unknown): string {
  if (!body || typeof body !== "object") return "";
  const record = body as Record<string, unknown>;
  if (typeof record.message === "string") return record.message;
  if (typeof record.error === "string") return record.error;
  return "";
}

async function responseError(response: Response) {
  const text = await response.text();
  let body: unknown = text;
  try {
    body = text ? JSON.parse(text) : undefined;
  } catch {
    // Keep non-JSON error bodies as text.
  }
  // The status stays on ApiError.status for callers that branch on it, but the
  // message shows only the server-provided detail: surfacing "HTTP 409" next to
  // an already localized sentence reads as implementation noise.
  const detail = errorMessage(body) || text;
  return new ApiError(response.status, detail || response.statusText, body);
}

export async function request(
  input: RequestInfo | URL,
  init: Omit<RequestInit, "body"> & { body?: BodyInit | object | null } = {},
) {
  const headers = new Headers(init.headers);
  let body = init.body;
  if (
    body != null &&
    typeof body === "object" &&
    !(body instanceof Blob) &&
    !(body instanceof FormData) &&
    !(body instanceof URLSearchParams) &&
    !(body instanceof ArrayBuffer) &&
    !ArrayBuffer.isView(body)
  ) {
    headers.set("Content-Type", "application/json");
    body = JSON.stringify(body);
  }
  const response = await authenticatedFetch(input, {
    ...init,
    headers,
    body: body as BodyInit | null | undefined,
  });
  if (!response.ok) throw await responseError(response);
  return response;
}

export async function requestJson<T>(
  input: RequestInfo | URL,
  init: Omit<RequestInit, "body"> & { body?: BodyInit | object | null } = {},
) {
  const response = await request(input, init);
  return (await response.json()) as T;
}

export function withQuery(
  path: string,
  values: Record<string, string | number | boolean | undefined>,
) {
  const query = new URLSearchParams();
  Object.entries(values).forEach(([key, value]) => {
    if (value !== undefined && value !== "") query.set(key, String(value));
  });
  const suffix = query.toString();
  return suffix ? `${path}?${suffix}` : path;
}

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
  // Older telemetry and preview fixtures can still carry these reasons.
  | "collector_unavailable"
  | "old_agent"
  | "node_heartbeat_missing"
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
      withQuery("/api/v1/network/overview", {
        cluster: params.cluster,
        node: params.node,
      }),
      { signal: options.signal },
    ),
  getPaths: (params, options = {}) =>
    requestJson<NetworkPathsResponse>(
      withQuery("/api/v1/network/paths", {
        snapshotId: params.snapshotId,
        cluster: params.cluster,
        node: params.node,
        cursor: params.cursor,
        limit: params.limit,
        transport: params.transport || undefined,
        state: params.state || undefined,
        source: params.source || undefined,
        destination: params.destination || undefined,
        sort: params.sort,
        order: params.order,
      }),
      { signal: options.signal },
    ),
  getPathSamples: (pathId, params, options = {}) =>
    requestJson<NetworkPathSamplesResponse>(
      withQuery(`/api/v1/network/paths/${encodeURIComponent(pathId)}/samples`, {
        snapshotId: params.snapshotId,
        rangeSeconds: params.rangeSeconds,
      }),
      { signal: options.signal },
    ),
};

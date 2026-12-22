import { ApiError } from "../../api.js";
import type {
  NetworkObservabilityClient,
  NetworkOverviewResponse,
  NetworkPathSamplesResponse,
  NetworkPathsResponse,
  NetworkPathsSort,
  NetworkProbeState,
  NetworkSampleRangeSeconds,
  NetworkSortOrder,
  NetworkTransport,
} from "../network-observability/api.js";
import type { NetworkObservabilityScope } from "../network-observability/scope.js";
import { toggleOverlayLayer, type OverlayLayerName, type OverlayLayers } from "./networkObservability.js";

export const POLL_INTERVAL_MS = 5000;
export const DEFAULT_PATHS_LIMIT = 50;

export interface NetworkTableQuery {
  transport: NetworkTransport | "";
  state: NetworkProbeState | "";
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

function isStatusError(error: unknown, status: number): boolean {
  return error instanceof ApiError && error.status === status;
}

function toObservabilityError(error: unknown): NetworkObservabilityError {
  if (!(error instanceof ApiError))
    return { kind: "error", status: null, message: error instanceof Error ? error.message : String(error) };
  const [kind, fallback]: [NetworkErrorKind, string] =
    error.status === 503
      ? ["unavailable", "Service temporarily unavailable"]
      : error.status === 409
        ? ["stale_snapshot", "Snapshot expired"]
        : ["error", `Request failed (${error.status})`];
  return { kind, status: error.status, message: error.message || fallback };
}

// Keep the selection while the snapshot still has it; otherwise the first path of the page, then of the overview.
function pickSelectedPathId(
  currentSelected: string | null,
  paths: NetworkPathsResponse,
  overview: NetworkOverviewResponse,
): string | null {
  const ids = [...paths.items, ...overview.paths].map((item) => item.pathId);
  return currentSelected && ids.includes(currentSelected) ? currentSelected : (ids[0] ?? null);
}

export class NetworkObservabilityController {
  private state: NetworkObservabilityState;
  private readonly listeners = new Set<(next: NetworkObservabilityState) => void>();
  private readonly api: NetworkObservabilityClient;
  private readonly pollIntervalMs: number;
  private readonly visibilityTarget: VisibilityTarget | null;
  private readonly timers: TimerAdapter;
  private readonly onDisabled?: () => void;
  private disposed = false;
  private started = false;
  private activeAbort: AbortController | null = null;
  private pollTimer: ReturnType<typeof setTimeout> | null = null;
  private requestSeq = 0;
  // Scope the cached overview was read for; a scope change forces a new overview.
  private overviewScope: NetworkObservabilityScope | null = null;

  constructor(options: NetworkObservabilityControllerOptions) {
    this.api = options.api;
    this.pollIntervalMs = options.pollIntervalMs ?? POLL_INTERVAL_MS;
    this.visibilityTarget =
      options.visibilityTarget === undefined ? (typeof document !== "undefined" ? document : null) : options.visibilityTarget;
    this.timers = options.timers ?? {
      setTimeout: (callback, delay) => setTimeout(callback, delay),
      clearTimeout: (handle) => clearTimeout(handle),
    };
    this.onDisabled = options.onDisabled;
    this.state = {
      scope: {
        cluster: (options.initialScope?.cluster ?? "").trim(),
        node: (options.initialScope?.node ?? "").trim(),
      },
      tableQuery: { ...DEFAULT_TABLE_QUERY },
      selectedPathId: null,
      rangeSeconds: 300,
      overlays: { business: true, diagnostic: true },
      paused: false,
      hidden: Boolean(this.visibilityTarget?.hidden),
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
  }

  getState(): NetworkObservabilityState {
    return this.state;
  }

  subscribe(listener: (state: NetworkObservabilityState) => void): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  start() {
    if (this.started || this.disposed) return;
    this.started = true;
    this.visibilityTarget?.addEventListener("visibilitychange", this.handleVisibilityChange);
    if (this.canPoll()) void this.runCycle({ fetchOverview: true });
  }

  stop() {
    if (!this.started) return;
    this.started = false;
    this.requestSeq += 1;
    this.clearPollTimer();
    this.abortInFlight();
    this.visibilityTarget?.removeEventListener("visibilitychange", this.handleVisibilityChange);
  }

  dispose() {
    if (this.disposed) return;
    this.stop();
    this.disposed = true;
    this.listeners.clear();
  }

  async refreshNow() {
    await this.runCycle({ fetchOverview: true });
  }

  async retryAfterDisabled() {
    if (this.disposed) return;
    this.update({ disabled: false, error: null });
    await this.runCycle({ fetchOverview: true });
  }

  async setScope(next: Partial<NetworkObservabilityScope>, pathId?: string) {
    const { scope, selectedPathId, tableQuery } = this.state;
    this.update({
      scope: { cluster: (next.cluster ?? scope.cluster).trim(), node: (next.node ?? scope.node).trim() },
      selectedPathId: pathId ?? selectedPathId,
      tableQuery: { ...tableQuery, cursor: "" },
    });
    await this.runCycle({ fetchOverview: true });
  }

  async setTableQuery(next: Partial<NetworkTableQuery>) {
    // Any change but a page turn starts again from the first page.
    const filterChanged = Object.values(next).some((value) => value !== undefined);
    const tableQuery = this.state.tableQuery;
    this.update({
      tableQuery: { ...tableQuery, ...next, cursor: next.cursor ?? (filterChanged ? "" : tableQuery.cursor) },
    });
    await this.runCycle({ fetchOverview: this.state.overview === null });
  }

  async selectPath(pathId: string | null) {
    this.update({ selectedPathId: pathId });
    if (!pathId) {
      this.update({ samples: null });
      return;
    }
    await this.refreshSamples();
  }

  async setRangeSeconds(rangeSeconds: NetworkSampleRangeSeconds) {
    this.update({ rangeSeconds });
    if (this.state.selectedPathId) await this.refreshSamples();
  }

  setPaused(paused: boolean) {
    if (paused === this.state.paused) return;
    this.update({ paused });
    this.haltOrResume(paused);
  }

  toggleOverlay(layer: OverlayLayerName) {
    this.update({ overlays: toggleOverlayLayer(this.state.overlays, layer) });
  }

  private readonly handleVisibilityChange = () => {
    if (this.disposed || !this.visibilityTarget) return;
    const hidden = Boolean(this.visibilityTarget.hidden);
    if (hidden === this.state.hidden) return;
    this.update({ hidden });
    this.haltOrResume(hidden);
  };

  // Pausing or hiding the tab stops polling and drops the request in flight; undoing it reloads at once.
  private haltOrResume(halt: boolean) {
    if (halt) {
      this.clearPollTimer();
      this.abortInFlight();
      if (this.state.refreshing || this.state.loading) this.update({ loading: false, refreshing: false });
    } else if (this.canSchedulePoll()) {
      void this.runCycle({ fetchOverview: true });
    }
  }

  private update(partial: Partial<NetworkObservabilityState>) {
    this.state = { ...this.state, ...partial };
    for (const listener of this.listeners) listener(this.state);
  }

  private clearPollTimer() {
    if (this.pollTimer === null) return;
    this.timers.clearTimeout(this.pollTimer);
    this.pollTimer = null;
  }

  private abortInFlight() {
    this.activeAbort?.abort();
    this.activeAbort = null;
  }

  private canPoll(): boolean {
    return !this.disposed && !this.state.disabled && !this.state.paused && !this.state.hidden;
  }

  private canSchedulePoll(): boolean {
    return this.started && this.canPoll();
  }

  private scheduleNextPoll() {
    this.clearPollTimer();
    if (!this.canSchedulePoll()) return;
    this.pollTimer = this.timers.setTimeout(() => {
      this.pollTimer = null;
      if (this.canSchedulePoll()) void this.runCycle({ fetchOverview: true });
    }, this.pollIntervalMs);
  }

  private overviewMatchesScope(): boolean {
    return this.overviewScope?.cluster === this.state.scope.cluster && this.overviewScope?.node === this.state.scope.node;
  }

  // Only the samples change when the cached overview still belongs to the current scope.
  private refreshSamples() {
    const cached = this.state.overview !== null && this.overviewMatchesScope();
    return this.runCycle({ fetchOverview: !cached, samplesOnly: cached });
  }

  private async fetchSnapshotChildren(overview: NetworkOverviewResponse, signal: AbortSignal) {
    const { tableQuery: query, scope } = this.state;
    const paths = await this.api.getPaths(
      {
        snapshotId: overview.snapshotId,
        cluster: scope.cluster || undefined,
        node: scope.node || undefined,
        cursor: query.cursor || undefined,
        limit: query.limit,
        transport: query.transport || undefined,
        state: query.state || undefined,
        source: query.source || undefined,
        destination: query.destination || undefined,
        sort: query.sort,
        order: query.order,
      },
      { signal },
    );
    const selectedPathId = pickSelectedPathId(this.state.selectedPathId, paths, overview);
    const samples = selectedPathId ? await this.fetchSamples(selectedPathId, overview, signal) : null;
    return { paths, selectedPathId, samples };
  }

  private fetchSamples(pathId: string, overview: NetworkOverviewResponse, signal: AbortSignal) {
    return this.api.getPathSamples(pathId, { snapshotId: overview.snapshotId, rangeSeconds: this.state.rangeSeconds }, { signal });
  }

  private async runCycle({ fetchOverview, samplesOnly = false }: { fetchOverview: boolean; samplesOnly?: boolean }) {
    if (this.disposed || this.state.disabled) return;
    this.clearPollTimer();
    this.abortInFlight();

    const seq = ++this.requestSeq;
    const controller = new AbortController();
    this.activeAbort = controller;
    const { signal } = controller;
    const requestScope = this.state.scope;
    const superseded = () => seq !== this.requestSeq || this.disposed || signal.aborted;
    const loadOverview = () =>
      this.api.getOverview({ cluster: requestScope.cluster || undefined, node: requestScope.node || undefined }, { signal });

    this.update({ loading: this.state.overview === null, refreshing: this.state.overview !== null });
    try {
      let overview = fetchOverview || !this.state.overview || !this.overviewMatchesScope() ? await loadOverview() : this.state.overview;
      let staleRefresh = this.state.staleRefresh;
      let children;
      try {
        if (samplesOnly && this.state.selectedPathId) {
          const samples = await this.fetchSamples(this.state.selectedPathId, overview, signal);
          if (!superseded()) this.update({ loading: false, refreshing: false, samples, error: null });
          return;
        }
        children = await this.fetchSnapshotChildren(overview, signal);
      } catch (error) {
        // The snapshot expired between requests: take a new one and read everything from it.
        if (!isStatusError(error, 409)) throw error;
        overview = await loadOverview();
        staleRefresh = { count: staleRefresh.count + 1, lastRefreshedAt: overview.serverTime };
        children = await this.fetchSnapshotChildren(overview, signal);
      }
      if (superseded()) return;
      this.overviewScope = requestScope;
      this.update({ loading: false, refreshing: false, overview, ...children, staleRefresh, lastUpdatedAt: overview.serverTime, error: null });
    } catch (error) {
      if (superseded() || (error instanceof Error && error.name === "AbortError")) return;
      if (isStatusError(error, 404)) {
        this.clearPollTimer();
        this.update({ loading: false, refreshing: false, disabled: true, error: null });
        this.onDisabled?.();
        return;
      }
      this.update({ loading: false, refreshing: false, error: toObservabilityError(error) });
    } finally {
      if (this.activeAbort === controller) this.activeAbort = null;
      if (seq === this.requestSeq && !this.disposed && !this.state.disabled) this.scheduleNextPoll();
    }
  }
}

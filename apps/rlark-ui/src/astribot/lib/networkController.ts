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

// What a cycle reads first; it reads everything that hangs off that too. The cached overview serves the later starts
// while it still belongs to the scope.
type CycleStart = "overview" | "paths" | "samples";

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
  private started = false;
  private activeAbort: AbortController | null = null;
  private pollTimer: ReturnType<typeof setTimeout> | null = null;
  private requestSeq = 0;
  // Scope the cached overview was read for; a scope change forces a new overview.
  private overviewScope: NetworkObservabilityScope | null = null;
  // Table query the shown paths were read for; another one leaves the paths to be read by whichever cycle comes next.
  private pathsQuery: NetworkTableQuery | null = null;

  constructor(
    private readonly api: NetworkObservabilityClient,
    scope: NetworkObservabilityScope,
  ) {
    this.state = {
      scope,
      tableQuery: { ...DEFAULT_TABLE_QUERY },
      selectedPathId: null,
      rangeSeconds: 300,
      overlays: { business: true, diagnostic: true },
      paused: false,
      hidden: document.hidden,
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
    this.started = true;
    document.addEventListener("visibilitychange", this.handleVisibilityChange);
    if (this.canPoll()) void this.runCycle("overview");
  }

  stop() {
    this.started = false;
    this.requestSeq += 1;
    this.clearPollTimer();
    this.abortInFlight();
    document.removeEventListener("visibilitychange", this.handleVisibilityChange);
  }

  async refreshNow() {
    // A path selected before the refresh answers aborts it, and then has to read the overview itself.
    this.overviewScope = null;
    await this.runCycle("overview");
  }

  async retryAfterDisabled() {
    this.update({ disabled: false, error: null });
    await this.runCycle("overview");
  }

  async setScope(next: Partial<NetworkObservabilityScope>, pathId?: string) {
    const { scope, selectedPathId, tableQuery } = this.state;
    this.update({
      scope: { cluster: (next.cluster ?? scope.cluster).trim(), node: (next.node ?? scope.node).trim() },
      selectedPathId: pathId ?? selectedPathId,
      tableQuery: { ...tableQuery, cursor: "" },
    });
    await this.runCycle("overview");
  }

  async setTableQuery(next: Partial<NetworkTableQuery>) {
    // Any change but a page turn starts again from the first page.
    const filterChanged = Object.values(next).some((value) => value !== undefined);
    const tableQuery = this.state.tableQuery;
    this.update({
      tableQuery: { ...tableQuery, ...next, cursor: next.cursor ?? (filterChanged ? "" : tableQuery.cursor) },
    });
    await this.runCycle("paths");
  }

  async selectPath(pathId: string) {
    this.update({ selectedPathId: pathId });
    await this.runCycle("samples");
  }

  async setRangeSeconds(rangeSeconds: NetworkSampleRangeSeconds) {
    this.update({ rangeSeconds });
    if (this.state.selectedPathId) await this.runCycle("samples");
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
    this.update({ hidden: document.hidden });
    this.haltOrResume(document.hidden);
  };

  // Pausing or hiding the tab stops polling and drops the request in flight; undoing it reloads at once.
  private haltOrResume(halt: boolean) {
    if (halt) {
      this.clearPollTimer();
      this.abortInFlight();
      if (this.state.refreshing || this.state.loading) this.update({ loading: false, refreshing: false });
    } else if (this.canSchedulePoll()) {
      void this.runCycle("overview");
    }
  }

  private update(partial: Partial<NetworkObservabilityState>) {
    this.state = { ...this.state, ...partial };
    for (const listener of this.listeners) listener(this.state);
  }

  private clearPollTimer() {
    if (this.pollTimer === null) return;
    clearTimeout(this.pollTimer);
    this.pollTimer = null;
  }

  private abortInFlight() {
    this.activeAbort?.abort();
    this.activeAbort = null;
  }

  private canPoll(): boolean {
    return !this.state.disabled && !this.state.paused && !this.state.hidden;
  }

  private canSchedulePoll(): boolean {
    return this.started && this.canPoll();
  }

  private scheduleNextPoll() {
    this.clearPollTimer();
    if (!this.canSchedulePoll()) return;
    this.pollTimer = setTimeout(() => {
      this.pollTimer = null;
      if (this.canSchedulePoll()) void this.runCycle("overview");
    }, POLL_INTERVAL_MS);
  }

  private overviewMatchesScope(): boolean {
    return this.overviewScope?.cluster === this.state.scope.cluster && this.overviewScope?.node === this.state.scope.node;
  }

  private fetchOverview(signal: AbortSignal) {
    const { cluster, node } = this.state.scope;
    return this.api.getOverview({ cluster: cluster || undefined, node: node || undefined }, { signal });
  }

  private async readSnapshot(overview: NetworkOverviewResponse, signal: AbortSignal) {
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
    return { overview, paths, selectedPathId, samples, lastUpdatedAt: overview.serverTime };
  }

  private fetchSamples(pathId: string, overview: NetworkOverviewResponse, signal: AbortSignal) {
    return this.api.getPathSamples(pathId, { snapshotId: overview.snapshotId, rangeSeconds: this.state.rangeSeconds }, { signal });
  }

  private async load(from: CycleStart, signal: AbortSignal): Promise<Partial<NetworkObservabilityState>> {
    const { selectedPathId, tableQuery } = this.state;
    const cached = from !== "overview" && this.overviewMatchesScope() ? this.state.overview : null;
    const overview = cached ?? (await this.fetchOverview(signal));
    try {
      if (cached && from === "samples" && selectedPathId && this.pathsQuery === tableQuery)
        return { samples: await this.fetchSamples(selectedPathId, cached, signal) };
      return await this.readSnapshot(overview, signal);
    } catch (error) {
      if (!isStatusError(error, 409)) throw error;
      // The snapshot expired between requests: take a new one and read everything from it.
      const renewed = await this.fetchOverview(signal);
      const staleRefresh = { count: this.state.staleRefresh.count + 1, lastRefreshedAt: renewed.serverTime };
      return { ...(await this.readSnapshot(renewed, signal)), staleRefresh };
    }
  }

  private async runCycle(from: CycleStart) {
    if (this.state.disabled) return;
    this.clearPollTimer();
    this.abortInFlight();
    const seq = ++this.requestSeq;
    const controller = new AbortController();
    this.activeAbort = controller;
    const superseded = () => seq !== this.requestSeq || controller.signal.aborted;
    const { overview, scope, tableQuery } = this.state;
    const settled = { loading: false, refreshing: false, error: null };

    this.update({ loading: overview === null, refreshing: overview !== null });
    try {
      const loaded = await this.load(from, controller.signal);
      if (superseded()) return;
      if (loaded.overview) this.overviewScope = scope;
      if (loaded.paths) this.pathsQuery = tableQuery;
      this.update({ ...settled, ...loaded });
    } catch (error) {
      if (superseded()) return;
      this.update(isStatusError(error, 404) ? { ...settled, disabled: true } : { ...settled, error: toObservabilityError(error) });
    } finally {
      if (this.activeAbort === controller) this.activeAbort = null;
      if (seq === this.requestSeq) this.scheduleNextPoll();
    }
  }
}

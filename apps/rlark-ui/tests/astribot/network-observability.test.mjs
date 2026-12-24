import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { ApiError, storeAuthSession } from "../../dist/test/api.js";
import { networkObservabilityApi } from "../../dist/test/astribot/network-observability/api.js";
import {
  buildNetworkObservabilityPath,
  parseNetworkObservabilityScope,
} from "../../dist/test/astribot/network-observability/scope.js";
import { parseAdminRoute } from "../../dist/test/utils/route.js";
import {
  calculateNoReplyRate,
  classifyPathStatus,
  formatNoReplyRate,
  isAnomalousPath,
} from "../../dist/test/astribot/lib/networkObservability.js";
import { extractTrendSeries } from "../../dist/test/astribot/lib/networkTrend.js";
import { POLL_INTERVAL_MS, NetworkObservabilityController } from "../../dist/test/astribot/lib/networkController.js";

function createStorage() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

function createVisibilityTarget(initialHidden = false) {
  const listeners = new Set();
  return {
    hidden: initialHidden,
    addEventListener(type, listener) {
      if (type === "visibilitychange") listeners.add(listener);
    },
    removeEventListener(type, listener) {
      if (type === "visibilitychange") listeners.delete(listener);
    },
    setHidden(nextHidden) {
      this.hidden = nextHidden;
      for (const listener of listeners) listener();
    },
  };
}

// A controller on a page whose tab visibility and timers the test drives.
function createController(t, api, visibility, fakeTimers) {
  const { document, setTimeout, clearTimeout } = globalThis;
  t.after(() => Object.assign(globalThis, { document, setTimeout, clearTimeout }));
  Object.assign(globalThis, { document: visibility, ...fakeTimers.timers });
  return new NetworkObservabilityController(api, { cluster: "", node: "" });
}

function createFakeTimers() {
  let nextId = 1;
  const pending = new Map();
  return {
    pending,
    timers: {
      setTimeout(callback, delayMs) {
        const id = nextId++;
        pending.set(id, { callback, delayMs });
        return id;
      },
      clearTimeout(id) {
        pending.delete(id);
      },
    },
    flushNext() {
      const entry = pending.entries().next();
      if (entry.done) return false;
      const [id, item] = entry.value;
      pending.delete(id);
      item.callback();
      return true;
    },
  };
}

function makeFixtureSnapshot(
  snapshotId = "snap-1",
  serverTime = "2026-12-01T12:00:00.000Z",
) {
  const hz01 = { name: "hz-01", uid: "uid-node-hz-01-7e31", clusterId: "hz" };
  const hz02 = { name: "hz-02", uid: "uid-node-hz-02-512d", clusterId: "hz" };
  const sz01 = { name: "sz-01", uid: "uid-node-sz-01-3c9a", clusterId: "sz" };
  const paths = [
    {
      pathId: "p-hz01-sz01-ssh",
      source: hz01,
      destination: sz01,
      transport: "ssh_relay",
      probeConfigured: true,
      businessExpected: true,
      health: {
        sourceOnline: true,
        destinationOnline: true,
        probeState: "healthy",
        reason: null,
      },
      probe: {
        windowStart: "2026-12-01T11:55:00.000Z",
        windowEnd: serverTime,
        lastUpdatedAt: serverTime,
        state: "fresh",
        settledCount: 30,
        timeoutCount: 0,
        disconnectCount: 0,
        successCount: 30,
        rttP50Ms: 110,
        rttP95Ms: 148,
        connectP50Ms: 4,
        connectP95Ms: 8,
      },
      business: {
        windowStart: "2026-12-01T11:59:50.000Z",
        windowEnd: serverTime,
        lastUpdatedAt: serverTime,
        state: "fresh",
        upBps: 18_400_000,
        downBps: 7_900_000,
      },
    },
    {
      pathId: "p-hz01-hz02-direct",
      source: hz01,
      destination: hz02,
      transport: "direct_tcp",
      probeConfigured: true,
      businessExpected: true,
      health: {
        sourceOnline: true,
        destinationOnline: true,
        probeState: "degraded",
        reason: null,
      },
      probe: {
        windowStart: "2026-12-01T11:55:00.000Z",
        windowEnd: serverTime,
        lastUpdatedAt: serverTime,
        state: "fresh",
        settledCount: 25,
        timeoutCount: 3,
        disconnectCount: 0,
        successCount: 22,
        rttP50Ms: 42,
        rttP95Ms: 88,
        connectP50Ms: 5,
        connectP95Ms: 12,
      },
      business: {
        windowStart: "2026-12-01T11:58:00.000Z",
        windowEnd: "2026-12-01T11:58:10.000Z",
        lastUpdatedAt: "2026-12-01T11:58:10.000Z",
        state: "stale",
        upBps: 0,
        downBps: 0,
      },
    },
  ];
  return {
    overview: {
      version: "network-observability/v1alpha1",
      snapshotId,
      serverTime,
      clusters: [
        { id: "hz", name: "Hangzhou" },
        { id: "sz", name: "Shenzhen" },
      ],
      nodes: [hz01, hz02, sz01],
      paths,
      coverage: {
        registeredNodes: 3,
        configuredProbes: 2,
        freshProbes: 2,
        expectedBusinessPaths: 2,
        freshBusinessPaths: 1,
        anomalies: 1,
        probeUpdatedAt: serverTime,
        businessUpdatedAt: serverTime,
        businessRateBps: 26_300_000,
      },
    },
    paths: {
      snapshotId,
      items: paths,
      nextCursor: null,
      total: paths.length,
    },
    samples: {
      snapshotId,
      pathId: paths[0].pathId,
      points: [
        {
          windowStart: "2026-12-01T11:55:00.000Z",
          windowEnd: "2026-12-01T11:56:00.000Z",
          probe: paths[0].probe,
          business: paths[0].business,
        },
        {
          windowStart: "2026-12-01T11:56:00.000Z",
          windowEnd: "2026-12-01T11:57:00.000Z",
          probe: null,
          business: null,
        },
        {
          windowStart: "2026-12-01T11:57:00.000Z",
          windowEnd: "2026-12-01T11:58:00.000Z",
          probe: { ...paths[0].probe, state: "stale", rttP95Ms: 162 },
          business: { ...paths[0].business, state: "stale", upBps: 12_000_000 },
        },
      ],
    },
  };
}

async function flushMicrotasks() {
  for (let index = 0; index < 12; index += 1) {
    await Promise.resolve();
  }
}

test("admin routing and deep-link helpers preserve cluster and node UID parameters", () => {
  assert.deepEqual(parseAdminRoute("/admin/network-observability"), {
    page: "network-observability",
    sub: "",
  });
  assert.deepEqual(
    parseNetworkObservabilityScope("?cluster=hz&node=uid-node-hz-01-7e31"),
    { cluster: "hz", node: "uid-node-hz-01-7e31" },
  );
  assert.equal(
    buildNetworkObservabilityPath({
      cluster: "hz",
      node: "uid-node-hz-01-7e31",
    }),
    "/admin/network-observability?cluster=hz&node=uid-node-hz-01-7e31",
  );
  assert.equal(
    buildNetworkObservabilityPath({ cluster: "", node: "" }),
    "/admin/network-observability",
  );
});

test("404 fallback preserves the node UID in the network route", async () => {
  const telemetryUid = "registry-uid";
  assert.equal(
    buildNetworkObservabilityPath({ cluster: "cluster-a", node: telemetryUid }),
    "/admin/network-observability?cluster=cluster-a&node=registry-uid",
  );

});

test("networkObservabilityApi encodes contract query params, forwards AbortSignal, and never falls back to mock data", async () => {
  globalThis.sessionStorage = createStorage();
  globalThis.localStorage = createStorage();
  globalThis.window = { dispatchEvent() {} };
  storeAuthSession("admin-jwt", "admin");

  const seen = [];
  const fixture = makeFixtureSnapshot();
  globalThis.fetch = async (input, init) => {
    seen.push({ url: String(input), init });
    if (String(input).startsWith("/api/v1/network/overview")) {
      return new Response(JSON.stringify(fixture.overview), { status: 200 });
    }
    if (String(input).startsWith("/api/v1/network/paths?")) {
      return new Response(JSON.stringify(fixture.paths), { status: 200 });
    }
    if (String(input).includes("/samples")) {
      return new Response(JSON.stringify(fixture.samples), { status: 200 });
    }
    return new Response(JSON.stringify({ message: "unavailable" }), {
      status: 503,
    });
  };

  const abortController = new AbortController();
  const overview = await networkObservabilityApi.getOverview(
    { cluster: "hz", node: "uid-node-hz-01-7e31" },
    { signal: abortController.signal },
  );
  assert.equal(overview.snapshotId, "snap-1");
  assert.equal(
    seen[0].url,
    "/api/v1/network/overview?cluster=hz&node=uid-node-hz-01-7e31",
  );
  assert.equal(seen[0].init.headers.get("Authorization"), "Bearer admin-jwt");
  assert.equal(seen[0].init.signal, abortController.signal);

  const paths = await networkObservabilityApi.getPaths({
    snapshotId: "snap-1",
    cluster: "hz",
    transport: "ssh_relay",
    state: "degraded",
    source: "uid-node-hz-01-7e31",
    destination: "uid-node-sz-01-3c9a",
    sort: "rttP95Ms",
    order: "desc",
    limit: 25,
  });
  assert.equal(paths.items.length, 2);
  assert.equal(
    seen[1].url,
    "/api/v1/network/paths?snapshotId=snap-1&cluster=hz&transport=ssh_relay&state=degraded&source=uid-node-hz-01-7e31&destination=uid-node-sz-01-3c9a&sort=rttP95Ms&order=desc&limit=25",
  );

  const samples = await networkObservabilityApi.getPathSamples(
    "path/with/slash",
    { snapshotId: "snap-1", rangeSeconds: 900 },
  );
  assert.equal(samples.points.length, 3);
  assert.equal(
    seen[2].url,
    "/api/v1/network/paths/path%2Fwith%2Fslash/samples?snapshotId=snap-1&rangeSeconds=900",
  );

  globalThis.fetch = async () =>
    new Response(JSON.stringify({ message: "db offline" }), { status: 503 });
  await assert.rejects(
    () => networkObservabilityApi.getOverview(),
    (error) => error instanceof ApiError && error.status === 503,
  );
});

test("controller enforces 5-second serial polling without overlapping requests", async (t) => {
  const fakeTimers = createFakeTimers();
  const visibility = createVisibilityTarget(false);
  let inFlight = 0;
  let maxInFlight = 0;
  let overviewCalls = 0;
  let releaseFirstOverview;

  const api = {
    getOverview: async () => {
      overviewCalls += 1;
      inFlight += 1;
      maxInFlight = Math.max(maxInFlight, inFlight);
      if (overviewCalls === 1) {
        await new Promise((resolve) => {
          releaseFirstOverview = resolve;
        });
      }
      inFlight -= 1;
      return makeFixtureSnapshot(`snap-${overviewCalls}`).overview;
    },
    getPaths: async ({ snapshotId }) => makeFixtureSnapshot(snapshotId).paths,
    getPathSamples: async (_pathId, { snapshotId }) =>
      makeFixtureSnapshot(snapshotId).samples,
  };

  const controller = createController(t, api, visibility, fakeTimers);
  controller.start();
  await flushMicrotasks();

  // While first cycle is still in flight, no poll timer may be scheduled.
  assert.equal(overviewCalls, 1);
  assert.equal(fakeTimers.pending.size, 0);

  releaseFirstOverview();
  await flushMicrotasks();

  assert.equal(fakeTimers.pending.size, 1);
  const scheduled = [...fakeTimers.pending.values()][0];
  assert.equal(scheduled.delayMs, POLL_INTERVAL_MS);
  assert.equal(controller.getState().overview.snapshotId, "snap-1");

  fakeTimers.flushNext();
  await flushMicrotasks();
  assert.equal(overviewCalls, 2);
  assert.equal(maxInFlight, 1);
  assert.equal(controller.getState().overview.snapshotId, "snap-2");
  assert.equal(fakeTimers.pending.size, 1);

  controller.stop();
  assert.equal(fakeTimers.pending.size, 0);
});

test("controller pauses polling and aborts in-flight requests when tab hides, then resumes on visible", async (t) => {
  const fakeTimers = createFakeTimers();
  const visibility = createVisibilityTarget(false);
  const signals = [];
  let overviewCalls = 0;

  const api = {
    getOverview: async (_params, options) => {
      overviewCalls += 1;
      signals.push(options.signal);
      if (overviewCalls === 2) {
        return new Promise((_resolve, reject) => {
          options.signal.addEventListener("abort", () => {
            const err = new Error("Aborted");
            err.name = "AbortError";
            reject(err);
          });
        });
      }
      return makeFixtureSnapshot(`snap-${overviewCalls}`).overview;
    },
    getPaths: async ({ snapshotId }) => makeFixtureSnapshot(snapshotId).paths,
    getPathSamples: async (_pathId, { snapshotId }) =>
      makeFixtureSnapshot(snapshotId).samples,
  };

  const controller = createController(t, api, visibility, fakeTimers);
  controller.start();
  await flushMicrotasks();
  assert.equal(overviewCalls, 1);
  assert.equal(fakeTimers.pending.size, 1);

  // Trigger second cycle, then hide the page while it is in flight.
  fakeTimers.flushNext();
  await flushMicrotasks();
  assert.equal(overviewCalls, 2);

  visibility.setHidden(true);
  await flushMicrotasks();
  assert.equal(signals[1].aborted, true);
  assert.equal(fakeTimers.pending.size, 0);
  assert.equal(controller.getState().hidden, true);
  assert.equal(controller.getState().error, null);

  // Restoring visibility resumes polling immediately.
  visibility.setHidden(false);
  await flushMicrotasks();
  assert.equal(overviewCalls, 3);
  assert.equal(controller.getState().hidden, false);
  assert.equal(controller.getState().overview.snapshotId, "snap-3");
  assert.equal(fakeTimers.pending.size, 1);

  controller.stop();
});

test("controller aborts previous in-flight request when scope changes", async (t) => {
  const fakeTimers = createFakeTimers();
  const visibility = createVisibilityTarget(false);
  const observedSignals = [];

  const api = {
    getOverview: async (params, options) => {
      observedSignals.push({
        cluster: params.cluster ?? "",
        signal: options.signal,
      });
      if (!params.cluster) {
        return new Promise((_resolve, reject) => {
          options.signal.addEventListener("abort", () => {
            const err = new Error("Aborted");
            err.name = "AbortError";
            reject(err);
          });
        });
      }
      return makeFixtureSnapshot(`snap-${params.cluster}`).overview;
    },
    getPaths: async ({ snapshotId }) => makeFixtureSnapshot(snapshotId).paths,
    getPathSamples: async (_pathId, { snapshotId }) =>
      makeFixtureSnapshot(snapshotId).samples,
  };

  const controller = createController(t, api, visibility, fakeTimers);
  controller.start();
  await flushMicrotasks();
  assert.equal(observedSignals.length, 1);
  assert.equal(observedSignals[0].signal.aborted, false);

  await controller.setScope({ cluster: "hz", node: "" });
  assert.equal(observedSignals[0].signal.aborted, true);
  assert.equal(controller.getState().overview.snapshotId, "snap-hz");
  assert.equal(controller.getState().error, null);

  controller.stop();
});

test("a path selected while paused still gets the table and the refresh asked for before it", async (t) => {
  const visibility = createVisibilityTarget(false);
  let overviews = 0;
  let held = false;
  const answer = (value) => (held ? new Promise(() => {}) : Promise.resolve(value));
  const queries = [];
  const api = {
    getOverview: () => answer(makeFixtureSnapshot(`snap-${++overviews}`).overview),
    getPaths: (query) => {
      queries.push(query.transport);
      return answer({ ...makeFixtureSnapshot(query.snapshotId).paths, total: query.transport ? 1 : 2 });
    },
    getPathSamples: async (_pathId, { snapshotId }) => makeFixtureSnapshot(snapshotId).samples,
  };
  const controller = createController(t, api, visibility, createFakeTimers());
  controller.start();
  await flushMicrotasks();
  controller.setPaused(true);
  const { pathId } = controller.getState().paths.items[0];
  const interrupt = async (work) => {
    held = true;
    void work();
    await flushMicrotasks();
    held = false;
    await controller.selectPath(pathId);
  };

  await interrupt(() => controller.setTableQuery({ transport: "ssh_relay" }));
  assert.equal(controller.getState().paths.total, 1);
  await controller.selectPath(pathId);
  assert.deepEqual(queries, ["", "ssh_relay", "ssh_relay"], "a table already read is not read again");

  await interrupt(() => controller.refreshNow());
  assert.equal(controller.getState().overview.snapshotId, "snap-3");
  controller.stop();
});

test("controller automatically refreshes stale snapshot on HTTP 409 and retries with new snapshotId", async (t) => {
  const fakeTimers = createFakeTimers();
  const visibility = createVisibilityTarget(false);
  let overviewVersion = 0;
  const pathsSnapshotIds = [];

  const api = {
    getOverview: async () => {
      overviewVersion += 1;
      return makeFixtureSnapshot(`snap-${overviewVersion}`).overview;
    },
    getPaths: async ({ snapshotId }) => {
      pathsSnapshotIds.push(snapshotId);
      if (snapshotId === "snap-1") {
        throw new ApiError(409, "snapshot expired");
      }
      return makeFixtureSnapshot(snapshotId).paths;
    },
    getPathSamples: async (_pathId, { snapshotId }) =>
      makeFixtureSnapshot(snapshotId).samples,
  };

  const controller = createController(t, api, visibility, fakeTimers);
  controller.start();
  await flushMicrotasks();

  assert.deepEqual(pathsSnapshotIds, ["snap-1", "snap-2"]);
  assert.equal(controller.getState().overview.snapshotId, "snap-2");
  assert.equal(controller.getState().staleRefresh.count, 1);
  assert.equal(controller.getState().error, null);

  controller.stop();
});

test("controller retains last good data on 503 failure and clears error on retry", async (t) => {
  const fakeTimers = createFakeTimers();
  const visibility = createVisibilityTarget(false);
  let shouldFail = false;
  let callCount = 0;

  const api = {
    getOverview: async () => {
      callCount += 1;
      if (shouldFail) {
        throw new ApiError(503, "telemetry store temporarily unavailable");
      }
      return makeFixtureSnapshot(`snap-${callCount}`).overview;
    },
    getPaths: async ({ snapshotId }) => makeFixtureSnapshot(snapshotId).paths,
    getPathSamples: async (_pathId, { snapshotId }) =>
      makeFixtureSnapshot(snapshotId).samples,
  };

  const controller = createController(t, api, visibility, fakeTimers);
  controller.start();
  await flushMicrotasks();
  assert.equal(controller.getState().overview.snapshotId, "snap-1");
  assert.equal(controller.getState().paths.items.length, 2);

  shouldFail = true;
  await controller.refreshNow();
  assert.equal(controller.getState().error.kind, "unavailable");
  assert.equal(controller.getState().error.status, 503);
  // Last good data must remain intact.
  assert.equal(controller.getState().overview.snapshotId, "snap-1");
  assert.equal(controller.getState().paths.items.length, 2);
  assert.equal(controller.getState().samples.points.length, 3);

  shouldFail = false;
  await controller.refreshNow();
  assert.equal(controller.getState().error, null);
  assert.equal(controller.getState().overview.snapshotId, "snap-3");

  controller.stop();
});

test("controller handles 404 disabled state, stops polling, and starts again on retry", async (t) => {
  const fakeTimers = createFakeTimers();
  const visibility = createVisibilityTarget(false);
  let enabled = false;

  const api = {
    getOverview: async () => {
      if (!enabled) throw new ApiError(404, "not found");
      return makeFixtureSnapshot("snap-live").overview;
    },
    getPaths: async ({ snapshotId }) => makeFixtureSnapshot(snapshotId).paths,
    getPathSamples: async (_pathId, { snapshotId }) =>
      makeFixtureSnapshot(snapshotId).samples,
  };

  const controller = createController(t, api, visibility, fakeTimers);
  controller.start();
  await flushMicrotasks();

  assert.equal(controller.getState().disabled, true);
  assert.equal(fakeTimers.pending.size, 0);

  enabled = true;
  await controller.retryAfterDisabled();
  assert.equal(controller.getState().disabled, false);
  assert.equal(controller.getState().overview.snapshotId, "snap-live");
  assert.equal(fakeTimers.pending.size, 1);

  controller.stop();
});

test("a refused overview is an error to show, not Pod metrics that are switched off", async (t) => {
  for (const status of [401, 403]) {
    const api = { getOverview: async () => { throw new ApiError(status, "refused"); } };
    const controller = createController(t, api, createVisibilityTarget(false), createFakeTimers());
    controller.start();
    await flushMicrotasks();
    const { disabled, error } = controller.getState();
    assert.deepEqual({ disabled, status: error.status }, { disabled: false, status });
    controller.stop();
  }
});

test("business and diagnostic overlays toggle independently and preserve source independence", (t) => {
  const overlaysAfter = (...layers) => {
    const controller = createController(t, {}, createVisibilityTarget(false), createFakeTimers());
    layers.forEach((layer) => controller.toggleOverlay(layer));
    return controller.getState().overlays;
  };
  assert.deepEqual(overlaysAfter("diagnostic"), { business: true, diagnostic: false });
  assert.deepEqual(overlaysAfter("business"), { business: false, diagnostic: true });

  const fixture = makeFixtureSnapshot();
  const paths = fixture.overview.paths;

  // Zero-denominator timeout rate must be null.
  assert.equal(
    calculateNoReplyRate({
      windowStart: null,
      windowEnd: null,
      lastUpdatedAt: null,
      state: "missing",
      settledCount: 0,
      timeoutCount: 0,
      disconnectCount: 0,
      successCount: 0,
      rttP50Ms: null,
      rttP95Ms: null,
      connectP50Ms: null,
      connectP95Ms: null,
    }),
    null,
  );

  // Stale business data does not affect probe anomaly classification.
  assert.equal(isAnomalousPath(paths[0]), false);
  assert.equal(isAnomalousPath(paths[1]), true);
  assert.equal(classifyPathStatus(paths[1], "en").key, "degraded");
  assert.equal(
    calculateNoReplyRate({
      ...paths[0].probe,
      settledCount: 10,
      timeoutCount: 1,
      disconnectCount: 2,
    }),
    0.3,
  );
  assert.equal(
    formatNoReplyRate(
      {
        ...paths[0].probe,
        settledCount: 10,
        timeoutCount: 1,
        disconnectCount: 2,
      },
      true,
    ),
    "30.0% (3/10)",
  );
  const unreachable = {
    ...paths[0],
    health: {
      ...paths[0].health,
      probeState: "unreachable",
      reason: "dial_failed",
    },
  };
  assert.equal(isAnomalousPath(unreachable), true);
  assert.equal(classifyPathStatus(unreachable, "en").key, "unreachable");
  const unconfirmed = {
    ...unreachable,
    health: { ...unreachable.health, reason: "sidecar_unconfirmed" },
  };
  assert.equal(isAnomalousPath(unconfirmed), false);
  assert.equal(classifyPathStatus(unconfirmed, "en").key, "unknown");
  const echoDown = {
    ...unreachable,
    health: {
      ...unreachable.health,
      probeState: "unknown",
      reason: "target_unavailable",
    },
  };
  assert.equal(isAnomalousPath(echoDown), false);
  assert.equal(classifyPathStatus(echoDown, "en").key, "unknown");
  assert.equal(
    classifyPathStatus(echoDown, "en").hint,
    "Echo workload unavailable",
  );
});

test("trend extraction preserves gaps and stale flags", () => {
  const fixture = makeFixtureSnapshot();
  const rttTrend = extractTrendSeries(fixture.samples.points, "rtt");
  assert.equal(rttTrend.points.length, 3);
  assert.equal(rttTrend.points[0].value, 148);
  assert.equal(rttTrend.points[1].value, null);
  assert.equal(rttTrend.points[2].stale, true);
  assert.deepEqual(rttTrend.points.map((point) => point.value === null), [false, true, false]);
  assert.deepEqual(rttTrend.points.map((point) => point.stale), [false, false, true]);
});

test("formal page uses shared page shell, scoped styles, and no sample fallback", async () => {
  const [pageSource, cssSource] = await Promise.all([
    readFile(
      new URL("../../src/astribot/network-observability/NetworkObservabilityPage.tsx", import.meta.url),
      "utf8",
    ),
    readFile(
      new URL("../../src/astribot/network-observability/network-observability.css", import.meta.url),
      "utf8",
    ),
  ]);

  assert.match(
    pageSource,
    /page-content resource-page network-observability-page/,
  );
  assert.doesNotMatch(pageSource, /NETWORK_OBS_V1ALPHA1|mockBackend/);
  const rootRule = cssSource.match(
    /\.network-observability-page \{([\s\S]*?)\}/,
  )?.[1];
  assert.ok(rootRule);
  assert.doesNotMatch(
    rootRule,
    /(?:^|\s)(?:padding|margin|width|height|min-height|overflow(?:-x|-y)?):/,
  );
});

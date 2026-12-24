import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";
import * as robotPower from "../dist/test/astribot/lib/robotPower.js";
import * as robotPowerNote from "../dist/test/astribot/lib/robotPowerNote.js";
import * as robotReasons from "../dist/test/astribot/lib/robotReasons.js";
import { extractStationMeta, fleetAlertLabel } from "../dist/test/astribot/lib/stationFleet.js";
import { defaultViewModeForCount, filterAndSortFleetItems } from "../dist/test/astribot/lib/stationFleetFilters.js";
import { computeFleetSummary, selectFleetSummary } from "../dist/test/astribot/lib/stationSummary.js";
import { computeVirtualWindow } from "../dist/test/astribot/lib/virtualWindow.js";

const station = (name, state) => ({
  metadata: { name, namespace: "robots" }, spec: { nodeUID: name },
  labels: { "rlark.io/robot-model": "s1u", ...(state ? { "rlark.io/power-state": state } : {}) },
  status: { node: { state: "Bound", conditions: [] } },
});

const source = readFileSync(new URL("../src/astribot/components/useRobotPower.ts", import.meta.url), "utf8");
const trackedSource = readFileSync(new URL("../src/astribot/components/useTrackedRequests.ts", import.meta.url), "utf8");

test("robot power mount effect re-enables state updates after StrictMode cleanup", () => {
  assert.match(trackedSource, /useEffect\(\(\) => \{\s*mounted\.current = true;\s*const running = timers\.current;\s*return \(\) => \{\s*mounted\.current = false;/);
});

test("fleet sorting puts severe alerts first with stable name ordering", () => {
  const result = filterAndSortFleetItems([station("z", "ready"), station("b", "estop"), station("a", "fault")], extractStationMeta);
  assert.deepEqual(result.map((item) => item.metadata.name), ["a", "b", "z"]);
});

test("fleet filters combine, and the other sorts fall back to cluster and name", () => {
  const old = station("s1u-10", "ready");
  old.clusterName = "a";
  old.status.node = { state: "Bound", reboots: 1, lastSeenTime: "2026-01-01T00:00:00Z" };
  const fresh = station("s1u-2", "powered");
  fresh.clusterName = "b";
  fresh.labels["rlark.io/robot-claim"] = "run-1";
  fresh.status.node = { state: "Bound", reboots: 1, lastSeenTime: "2026-01-02T00:00:00Z" };
  const names = (filters) => filterAndSortFleetItems([old, fresh], extractStationMeta, filters).map((item) => item.metadata.name);
  assert.deepEqual(names({}), ["s1u-2", "s1u-10"]);
  assert.deepEqual(names({ sort: "heartbeat" }), ["s1u-2", "s1u-10"]);
  assert.deepEqual(names({ sort: "restarts" }), ["s1u-10", "s1u-2"]);
  assert.deepEqual(names({ power: "powered" }), ["s1u-2", "s1u-10"], "a running driver is powered too");
  assert.deepEqual(names({ power: "running" }), ["s1u-10"]);
  assert.deepEqual(names({ occupancy: "occupied" }), ["s1u-2"]);
  assert.deepEqual(names({ occupancy: "idle", model: "s1u" }), ["s1u-10"]);
  assert.deepEqual(names({ q: " S1U-1 " }), ["s1u-10"]);
  assert.deepEqual(names({ alertOnly: true }), []);
});

test("an alert names the gravest cause", () => {
  const cause = (labels, state = "Bound") => {
    const item = station("robot", "ready");
    item.labels = { ...item.labels, ...labels };
    item.status.node.state = state;
    const meta = extractStationMeta(item);
    return [meta.alertSeverity, meta.alertReason[1]];
  };
  const selfCheck = { "rlark.io/self-check-state": "failed" };
  const maintenance = { "rlark.io/maintenance-state": "waiting" };
  assert.deepEqual(cause({ ...selfCheck, "rlark.io/power-state": "estop" }, "Offline"), [3, "Emergency stop"]);
  assert.deepEqual(cause(selfCheck, "Offline"), [3, "Self-check failed"]);
  assert.deepEqual(cause(maintenance, "Conflict"), [2, "Conflict"]);
  assert.deepEqual(cause(maintenance), [1, "Maintenance"]);
  assert.deepEqual(cause({}), [0, ""]);
});

test("all clear is a ready robot with nothing to see to: no alert, no call, home where wanted", () => {
  assert.equal(extractStationMeta(station("ok", "ready")).allClear, true);
  assert.equal(extractStationMeta(station("stopped", "powered")).allClear, false);
  assert.equal(extractStationMeta(station("fault", "fault")).allClear, false);
  const calling = station("calling", "ready");
  calling.annotations = { "rlark.io/robot-call": "true" };
  assert.equal(extractStationMeta(calling).allClear, false);
  const away = station("away", "ready");
  away.labels = { ...away.labels, "rlark.io/robot-pose": "home", "rlark.io/pose-state": "away" };
  assert.equal(extractStationMeta(away).allClear, false);
});

test("an alert reads as its reason and detail in the console's language, and as nothing without one", () => {
  const label = (item, zh) => fleetAlertLabel(extractStationMeta(item), zh);
  assert.equal(label(station("ok", "ready"), true), "");
  assert.equal(label(station("estop", "estop"), true), "急停");
  assert.equal(label(station("estop", "estop"), false), "Emergency stop");
  const failed = station("failed", "ready");
  failed.labels = { ...failed.labels, "rlark.io/self-check-state": "failed" };
  failed.annotations = { "rlark.io/self-check": JSON.stringify({ failed: [{ name: "disk", detail: "full" }, { name: "clock", detail: "off" }] }) };
  assert.equal(label(failed, true), "自检没过：disk full、clock off");
  assert.equal(label(failed, false), "Self-check failed: disk full, clock off");
});

test("a robot returned to its vendor counts as with the vendor", () => {
  const returned = station("returned");
  returned.labels = { ...returned.labels, "rlark.io/robot-holder": "vendor" };
  assert.equal(extractStationMeta(returned).vendorHeld, true);
  assert.equal(extractStationMeta(station("ours", "ready")).vendorHeld, false);
});

test("virtual windows clamp bounds and retain fixed row geometry", () => {
  assert.deepEqual(computeVirtualWindow({ totalCount: 1000, scrollTop: 1000, viewportHeight: 400, rowHeight: 40, overscan: 2 }), {
    startIndex: 23, endIndex: 37, offsetTop: 920, totalHeight: 40000,
  });
  assert.deepEqual(computeVirtualWindow({ totalCount: 2, scrollTop: 900, viewportHeight: 300, rowHeight: 50 }), {
    startIndex: 2, endIndex: 2, offsetTop: 100, totalHeight: 100,
  });
  assert.equal(defaultViewModeForCount(13, null), "table");
  assert.equal(defaultViewModeForCount(13, "wall"), "wall");
});

// The hook outside React: its state slots, its timers on a clock of their own, and the Gateway's setRobotPower.
function loadPower(setRobotPower, refreshAll) {
  const transpile = (text) => ts.transpileModule(text, { compilerOptions: {
    target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS,
  } }).outputText;
  const state = [];
  const hooks = {
    useEffect: (effect) => effect(),
    useRef: (current) => ({ current }),
    useState: (initial) => {
      const slot = { value: initial };
      state.push(slot);
      return [initial, (next) => { slot.value = typeof next === "function" ? next(slot.value) : next; }];
    },
  };
  const timers = new Map();
  const clock = { now: 0 };
  let sequence = 0;
  const reads = { individual: 0 };
  const window = {
    setTimeout: (callback, delay) => {
      const timerId = ++sequence;
      timers.set(timerId, { callback, at: clock.now + delay });
      return timerId;
    },
    clearTimeout: (timerId) => timers.delete(timerId),
  };
  const tracked = {};
  runInNewContext(transpile(trackedSource), { exports: tracked, window, require: () => hooks });
  const exports = {};
  runInNewContext(transpile(source), {
    exports, performance: { now: () => clock.now }, window,
    require(name) {
      if (name === "react") return hooks;
      if (name === "./useTrackedRequests") return tracked;
      if (name === "../api") return { stationsApi: { setRobotPower } };
      if (name === "../i18n") return { bilingual: (zh) => (zhText, enText) => (zh ? zhText : enText) };
      if (name === "./ConfirmDialog") return { confirmInPage: async () => true };
      if (name === "../lib/robotPower") return robotPower;
      if (name === "../lib/robotPowerNote") return robotPowerNote;
      if (name === "../lib/robotReasons") return robotReasons;
      throw new Error(`Unexpected module ${name}`);
    },
  });
  const power = exports.useRobotPower(false, undefined, {
    observe: async (live) => { reads.individual += live.length; return {}; },
    refreshAll,
  });
  // The slots of requests and batch, in the order the hook declares its state.
  return { power, timers, clock, reads, pending: state[0], message: state[1], requests: state[4], batch: state[5] };
}
const powerTargets = (count) => Array.from({ length: count }, (_, index) => ({ key: `robots/robot-${index}`, node: `robot-${index}`, namespace: "robots" }));
const start = { desired: "ready", action: "driver_on", label: "Start drivers" };

test("five power targets use one fleet refresh per round and settle from the returned Node state", async () => {
  const targets = powerTargets(5);
  let refreshes = 0;
  const { power, timers, clock, reads, requests } = loadPower(async (robots) => robots.map((robot) => ({ ...robot, status: 200, reason: "" })), async () => {
    refreshes++;
    if (refreshes === 1) throw new Error("temporary Nodes list failure");
    return Object.fromEntries(targets.slice(0, 4).map(({ key, node, namespace }, index) => [key, {
      metadata: { name: node, namespace, labels: { "rlark.io/power-state": index === 0 ? "ready" : "powered" },
        annotations: { "rlark.io/power": JSON.stringify({ waiting: "driver starting" }) } },
    }]));
  });
  await power.set(targets, start);
  assert.equal(requests.value[targets[0].key].phase, "accepted");

  for (let round = 1; round <= 6; round++) {
    clock.now = round * 5000;
    for (const [timerId, { at, callback }] of [...timers]) {
      if (at <= clock.now) {
        timers.delete(timerId);
        await callback();
      }
    }
    assert.equal(refreshes, round);
    assert.equal(reads.individual, 0);
    if (round === 2) {
      assert.equal(requests.value[targets[0].key].phase, "observed");
      assert.equal(requests.value[targets[1].key].phase, "accepted");
      assert.equal(requests.value[targets[1].key].waiting, "driver starting");
    }
  }
  for (const { key } of targets.slice(1)) assert.equal(requests.value[key].phase, "unconfirmed");
  assert.equal(requests.value[targets[1].key].waiting, "driver starting");
  assert.equal(requests.value[targets[4].key].waiting, undefined);
  assert.equal(timers.size, 0);
});

test("the power of 128 robots is one request, and a failed row stands alone", async () => {
  const calls = [];
  const { power, batch, requests, message, timers, clock } = loadPower(async (robots, desired) => {
    calls.push({ robots, desired });
    return robots.map((robot, index) => index === 5 ? { ...robot, status: 409, reason: "superseded" } : { ...robot, status: 200, reason: "" });
  });
  await power.set(powerTargets(128), start);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].robots.length, 128);
  assert.equal(JSON.stringify(calls[0].robots[5]), '{"namespace":"robots","name":"robot-5"}');
  assert.equal(calls[0].desired, "ready");
  assert.deepEqual([batch.value.total, batch.value.succeeded, batch.value.failed, batch.value.running], [128, 127, 1, 0]);
  assert.equal(message.value, "robot-5: a later request is written already");
  assert.equal(requests.value["robots/robot-5"].phase, "failed");
  assert.equal(requests.value["robots/robot-6"].phase, "accepted");
  // The failed row's line goes after a while; the page's message keeps the reason.
  clock.now = 20000;
  for (const { at, callback } of [...timers.values()]) if (at === clock.now) await callback();
  assert.equal(requests.value["robots/robot-5"], undefined);
});

test("a power-off goes out while the power-on before it is unanswered, and stands when that is answered late", async () => {
  const answers = [];
  const { power, batch, requests, pending } = loadPower((robots) => new Promise((resolve) => answers.push((status, reason = "") =>
    resolve(robots.map((robot) => ({ ...robot, status, reason }))))));
  const [target] = powerTargets(1);
  const turn = () => new Promise((resolve) => setImmediate(resolve));
  const on = power.set([target], { desired: "ready", action: "power_on", label: "On" });
  await turn();
  const off = power.set([target], { desired: "off", action: "power_off", label: "Off" });
  await turn();
  assert.equal(answers.length, 2);
  answers[1](200);
  await off;
  answers[0](409, "superseded");
  await on;
  assert.equal(requests.value[target.key].label, "Off");
  assert.equal(requests.value[target.key].phase, "accepted");
  assert.equal(batch.value.label, "Off");
  assert.equal(batch.value.succeeded, 1);
  assert.equal(pending.value, false);
});

test("a robot a newer request took over is no longer followed for the older one", async () => {
  const { power, timers, reads, requests } = loadPower(async (robots) => robots.map((robot) => ({ ...robot, status: 200, reason: "" })));
  const targets = powerTargets(2);
  await power.set(targets, start);
  await power.set(targets.slice(0, 1), { desired: "off", action: "power_off", label: "Off" });
  const first = [...timers.values()];
  assert.equal(first.length, 2);
  for (const { callback } of first) await callback();
  // The older request reads the robot it still owns, the newer one the other.
  assert.equal(reads.individual, 2);
  assert.equal(requests.value[targets[0].key].label, "Off");
  assert.equal(requests.value[targets[1].key].label, "Start drivers");
});

test("fleet summaries use canonical phases and per-cluster counts", () => {
  const ready = { ...station("robot", "ready"), clusterID: "second" };
  const offline = { ...station("offline", "off"), clusterID: "second",
    status: { node: { state: "Offline" } } };
  const retired = { ...station("removed"), clusterID: "first", labels: {}, spec: { nodeUID: "removed", retired: true } };
  const summary = computeFleetSummary([ready, offline, retired], extractStationMeta);
  assert.deepEqual(summary.byPhase, { Bound: 1, Offline: 1, Conflict: 0, Retired: 1, Unknown: 0 });
  assert.equal(summary.robots, 2);
  assert.deepEqual(summary.clusters.map(({ clusterId, namespace, total, robots, bound, offline }) =>
    ({ clusterId, namespace, total, robots, bound, offline })), [
    { clusterId: "first", namespace: "robots", total: 1, robots: 0, bound: 0, offline: 0 },
    { clusterId: "second", namespace: "robots", total: 2, robots: 2, bound: 1, offline: 1 },
  ]);
  const pendingReport = computeFleetSummary([{ ...station("pending"), status: undefined }], extractStationMeta);
  assert.equal(pendingReport.byPhase.Unknown, 1);
});

test("the default view uses locally detected robots when enrollment counts miss them", () => {
  const local = computeFleetSummary(Array.from({ length: 13 }, (_, index) => station(`robot-${index}`, "ready")), extractStationMeta);
  const server = {
    ...local, robots: 0, otherNodes: 13, clusters: local.clusters.map((cluster) => ({ ...cluster, robots: 0 })),
  };
  assert.equal(server.robots, 0);
  assert.equal(defaultViewModeForCount(selectFleetSummary(server, local).robots, null), "table");
  assert.equal(selectFleetSummary(undefined, local), local);
  assert.equal(selectFleetSummary(server, computeFleetSummary([], extractStationMeta)), server);
});

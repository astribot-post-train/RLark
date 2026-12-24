import assert from "node:assert/strict";
import test from "node:test";

import { readAllPages } from "../dist/test/astribot/lib/readAllPages.js";
import { newRequestID } from "../dist/test/astribot/lib/requestID.js";
import {
  clearRejoinObservations,
  publishRejoinObservation,
  readRejoinObservation,
  subscribeRejoinObservation,
} from "../dist/test/astribot/lib/rejoinObservations.js";
import {
  describeRejoin,
  isRobotRejoinOperation,
  machinesForRejoin,
  pickRejoinOperation,
  readRejoinTracks,
  rejoinBusy,
  rejoinCoarseKey,
  rejoinConditionReason,
  rejoinObservation,
  robotModelForRejoin,
  writeRejoinTrack,
} from "../dist/test/astribot/lib/robotRejoinTask.js";

const operation = (name, nodeName, clusterID, phase, extra = {}) => ({
  metadata: { name, creationTimestamp: extra.created ?? "2026-11-27T06:00:00Z" },
  spec: { action: "Join", nodeName, clusterID, requestID: extra.requestID ?? `rejoin-${name}` },
  status: { phase, stage: extra.stage, conditions: extra.conditions },
});

test("a rejoin task is kept on its own cluster, node and operation id", () => {
  const now = Date.parse("2026-11-27T07:00:00Z");
  const ops = [
    operation("join-rejoin-aaaa", "s1u-02-x86", "cluster-a", "Running", { stage: "VerifyNode", requestID: "rejoin-card1" }),
    operation("join-rejoin-bbbb", "s1u-01-x86", "cluster-a", "Failed", { requestID: "rejoin-card2", conditions: [{ type: "Progressing", status: "False", reason: "EntryUnreachable", message: "hub silent" }] }),
    operation("join-rejoin-cccc", "s1u-02-x86", "cluster-b", "Running", { requestID: "rejoin-card3" }),
    operation("node-op-dddd", "s1u-02-x86", "cluster-a", "Running", { requestID: "remove-1" }),
  ];
  ops[3].spec.action = "Remove";
  const picked = pickRejoinOperation(ops, { clusterID: "cluster-a", nodeName: "s1u-02-x86" }, undefined, now);
  assert.equal(picked.metadata.name, "join-rejoin-aaaa");
  assert.equal(pickRejoinOperation(ops, { clusterID: "cluster-a", nodeName: "s1u-01-x86" }, { clusterID: "cluster-a", nodeName: "s1u-01-x86", operationName: "join-rejoin-bbbb" }, now).metadata.name, "join-rejoin-bbbb");
  assert.equal(pickRejoinOperation(ops, { clusterID: "cluster-b", nodeName: "s1u-02-x86" }, undefined, now).metadata.name, "join-rejoin-cccc");
  assert.equal(pickRejoinOperation(ops, { clusterID: "cluster-a", nodeName: "s1u-09-x86" }, undefined, now), undefined);
  assert.equal(isRobotRejoinOperation(ops[3], "cluster-a", "s1u-02-x86"), false);
});

test("progress, success and failure use the operation's own phase and condition", () => {
  const running = describeRejoin("Running", "Preflight", "", true);
  assert.match(running.text, /重接进行中/);
  assert.match(running.text, /节点 Ready/, "the stage after the completed one");
  assert.match(describeRejoin("Pending", undefined, "", false).text, /Pre-check/);
  assert.equal(running.alert, false);
  const done = describeRejoin("Succeeded", "VerifyAddons", "", false);
  assert.equal(done.text, "Rejoin finished");
  const failed = operation("join-rejoin-bbbb", "s1u-01-x86", "cluster-a", "Failed", {
    conditions: [
      { type: "Ready", status: "True", reason: "Ignored", message: "not the failure" },
      { type: "Progressing", status: "False", reason: "EntryUnreachable", message: "the entry device did not answer" },
    ],
  });
  const reason = rejoinConditionReason(failed);
  assert.match(reason, /EntryUnreachable/);
  assert.match(reason, /the entry device did not answer/);
  const view = describeRejoin("Failed", "Preflight", reason, true);
  assert.equal(view.alert, true);
  assert.match(view.text, /重接失败：EntryUnreachable: the entry device did not answer/);
  const blocked = describeRejoin("Blocked", "", "credentials missing", false);
  assert.match(blocked.text, /Rejoin blocked: credentials missing/);
});

test("the remembered task is per cluster and node, and a request id is a DNS label", () => {
  const saved = [];
  const storage = {
    getItem: () => JSON.stringify(saved),
    setItem: (_key, value) => { saved.splice(0, saved.length, ...JSON.parse(value)); },
  };
  writeRejoinTrack(storage, { clusterID: "cluster-a", nodeName: "s1u-02-x86", operationName: "join-rejoin-aaaa" });
  writeRejoinTrack(storage, { clusterID: "cluster-a", nodeName: "s1u-02-x86", operationName: "join-rejoin-bbbb" });
  writeRejoinTrack(storage, { clusterID: "cluster-b", nodeName: "s1u-02-x86", operationName: "join-rejoin-cccc" });
  const tracks = readRejoinTracks(storage);
  assert.equal(tracks.length, 2);
  assert.equal(tracks.find((track) => track.clusterID === "cluster-a").operationName, "join-rejoin-bbbb");
  assert.equal(tracks.find((track) => track.clusterID === "cluster-b").operationName, "join-rejoin-cccc");
  const id = newRequestID("card", 1_700_000_000_000, () => 0.5);
  assert.match(id, /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/);
  assert.ok(id.length <= 63);
  assert.equal(robotModelForRejoin("S1U"), "s1u");
  assert.equal(robotModelForRejoin("not a model"), undefined);
});

test("only one joined machine of this cluster and node is eligible", () => {
  const machines = [
    { name: "m1", phase: "Joined", node_name: "s1u-02-x86", machine_type: "Robot", cluster_id: "cluster-a" },
    { name: "m2", phase: "Joined", node_name: "s1u-02-x86", machine_type: "Robot", cluster_id: "cluster-b" },
    { name: "m3", phase: "Discovered", node_name: "s1u-02-x86", machine_type: "Robot", cluster_id: "cluster-a" },
    { name: "m4", phase: "Joined", node_name: "s1u-02-x86", machine_type: "Server", cluster_id: "cluster-a" },
  ];
  assert.deepEqual(machinesForRejoin(machines, "cluster-a", "s1u-02-x86").map((machine) => machine.name), ["m1"]);
  assert.deepEqual(machinesForRejoin(machines, "cluster-c", "s1u-02-x86"), []);
});

test("an operation that does not name this cluster is not this card's task", () => {
  const unnamed = operation("join-rejoin-eeee", "s1u-02-x86", undefined, "Running", { requestID: "rejoin-card9" });
  assert.equal(isRobotRejoinOperation(unnamed, "cluster-a", "s1u-02-x86"), false);
  assert.equal(pickRejoinOperation([unnamed], { clusterID: "cluster-a", nodeName: "s1u-02-x86" }, { clusterID: "cluster-a", nodeName: "s1u-02-x86", operationName: "join-rejoin-eeee" }, Date.parse("2026-11-27T07:00:00Z")), undefined);
});

test("list pages follow continue to the last page", async () => {
  const calls = [];
  const items = await readAllPages(async (pageToken) => {
    calls.push(pageToken);
    if (!pageToken) return { items: [operation("join-rejoin-aaaa", "n", "c", "Running")], continue: "page-2" };
    return { items: [operation("join-rejoin-bbbb", "n", "c", "Failed")], continue: "" };
  });
  assert.deepEqual(calls, [undefined, "page-2"]);
  assert.deepEqual(items.map((item) => item.metadata.name), ["join-rejoin-aaaa", "join-rejoin-bbbb"]);
});

test("the accept sketch is not a phase, and a stage change does not change the page state key", () => {
  const track = { clusterID: "cluster-a", nodeName: "s1u-02-x86", operationName: "join-rejoin-aaaa" };
  const reading = rejoinObservation({ track }, true);
  assert.match(reading.text, /正在读取 join-rejoin-aaaa/);
  assert.equal(reading.alert, false);
  const preflight = operation("join-rejoin-aaaa", "s1u-02-x86", "cluster-a", "Running", { stage: "Preflight", requestID: "rejoin-card" });
  const verify = operation("join-rejoin-aaaa", "s1u-02-x86", "cluster-a", "Running", { stage: "VerifyNode", requestID: "rejoin-card" });
  assert.equal(rejoinCoarseKey({ track, operation: preflight }), rejoinCoarseKey({ track, operation: verify }));
  assert.match(rejoinObservation({ track, operation: verify }, true).text, /RLark 登记/);
  assert.equal(rejoinBusy({ track }), true);
  assert.equal(rejoinBusy({ track, operation: verify }), true);
  assert.equal(rejoinBusy({ error: "重接没有提交：没有 Machine" }), false);
  const failed = operation("join-rejoin-aaaa", "s1u-02-x86", "cluster-a", "Failed", {
    requestID: "rejoin-card",
    conditions: [{ type: "Progressing", status: "False", reason: "EntryUnreachable", message: "hub silent" }],
  });
  assert.equal(rejoinBusy({ track, operation: failed }), false);
  const failedView = rejoinObservation({ track, operation: failed }, true);
  assert.equal(failedView.alert, true);
  assert.match(failedView.text, /EntryUnreachable: hub silent/);
});

test("a stage update is published only to that card", () => {
  clearRejoinObservations();
  const seen = [];
  const stopA = subscribeRejoinObservation("ns/a", () => seen.push(readRejoinObservation("ns/a")?.text ?? ""));
  const stopB = subscribeRejoinObservation("ns/b", () => seen.push("b"));
  const view = { phase: "Running", text: "重接进行中 · 安装并入网", title: "重接进行中 · 安装并入网", alert: false };
  publishRejoinObservation("ns/a", view);
  publishRejoinObservation("ns/a", view);
  assert.deepEqual(seen, ["重接进行中 · 安装并入网"]);
  assert.equal(readRejoinObservation("ns/b"), undefined);
  stopA();
  stopB();
  clearRejoinObservations();
});

test("the demo's rejoin goes through the stages in order", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 1_800_000_000_000 });
  globalThis.sessionStorage ??= { getItem: () => null, setItem() {} };
  const { rejoinRoute } = await import("../dist/test/astribot/mockRejoin.js");
  const { mockStationClusterNames } = await import("../dist/test/astribot/mockStations.js");
  const call = async (method, path, body) => (await rejoinRoute(method, path,
    new Request(`http://console.test${path}`, { method, body: body && JSON.stringify(body) }))).json();
  const { data } = await call("POST", "/api/v1/station/machines/machine-s1u-02/rejoin",
    { cluster_id: mockStationClusterNames.robot, request_id: "demo" });
  const lines = [];
  for (let second = 0; second < 7; second++) {
    const { status } = await call("GET", `/api/v1/station/node-operations/${data.metadata.name}`);
    lines.push(describeRejoin(status.phase, status.stage, "", false).text);
    t.mock.timers.tick(1000);
  }
  assert.deepEqual([...new Set(lines)], [["Pending"], ["Running", "Preflight"], ["Running", "VerifyNode"], ["Succeeded", "VerifyRLark"]]
    .map(([phase, completed]) => describeRejoin(phase, completed, "", false).text));
});

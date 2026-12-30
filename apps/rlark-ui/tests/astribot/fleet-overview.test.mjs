import assert from "node:assert/strict";
import test from "node:test";
import {
  CLOCK_OFFSET_LIMIT_MS,
  CLOCK_REPORT_ANNOTATION,
  CLOCK_STATE_LABEL,
  clockStateLabel,
  clockTone,
  formatClockOffset,
  isClockOffsetOutOfRange,
  parseClockReport,
  readNodeClock,
  summarizeFleetClock,
} from "../../dist/test/astribot/lib/clockSync.js";
import {
  buildFleetOverview,
  computeFleetHealthPill,
  stationAlertPath,
  stationRobotPath,
} from "../../dist/test/astribot/lib/fleetOverview.js";

test("clockSync parses valid/partial/invalid annotations and formats offsets", () => {
  assert.equal(CLOCK_OFFSET_LIMIT_MS, 20);
  assert.equal(parseClockReport(undefined, undefined), undefined);
  assert.equal(parseClockReport("not-json", undefined), undefined);

  const locked = parseClockReport(
    JSON.stringify({
      offset_ms: -0.075,
      round_trip_ms: 0.911,
      frequency_ppm: -1.69,
      source: "10.254.240.1",
      device: "/dev/ptp0",
    }),
    "locked",
  );
  assert.equal(locked?.state, "locked");
  assert.equal(locked?.offset_ms, -0.075);
  assert.equal(locked?.round_trip_ms, 0.911);
  assert.equal(locked?.frequency_ppm, -1.69);
  assert.equal(locked?.device, "/dev/ptp0");
  assert.equal(clockTone(locked), "ok");
  assert.equal(clockStateLabel(locked.state, true), "已锁定");

  const drifting = parseClockReport(
    JSON.stringify({ offset_ms: -10169.432, round_trip_ms: 2.442, frequency_ppm: 500 }),
    "slewing",
  );
  assert.equal(isClockOffsetOutOfRange(drifting?.offset_ms), true);
  assert.equal(clockTone(drifting), "warn");
  assert.equal(formatClockOffset(drifting?.offset_ms), "-10169.432 ms");
  assert.equal(formatClockOffset(drifting?.offset_ms, { signed: false, compact: true }), "10.2s");
  assert.equal(formatClockOffset(0.005), "+0.005 ms");
  assert.equal(formatClockOffset(undefined), "—");

  const contested = readNodeClock({
    metadata: {
      labels: { [CLOCK_STATE_LABEL]: "contested" },
      annotations: { [CLOCK_REPORT_ANNOTATION]: JSON.stringify({ contested: 2, surplus: 1 }) },
    },
  });
  assert.equal(contested?.state, "contested");
  assert.equal(clockTone(contested), "danger");
  assert.equal(clockStateLabel("contested", true), "时钟冲突");
});

test("summarizeFleetClock computes P95, max, locked and over-limit counts", () => {
  const entries = Array.from({ length: 20 }, (_, i) => ({
    name: `s1u-${i + 1}`,
    report: { state: i === 19 ? "slewing" : "locked", offset_ms: i === 19 ? -10169.432 : i * 0.2 },
  }));
  const summary = summarizeFleetClock(entries);
  assert.equal(summary.sampleCount, 20);
  assert.equal(summary.lockedCount, 19);
  assert.equal(summary.overLimitCount, 1);
  assert.equal(summary.contestedCount, 0);
  assert.equal(summary.maxOffsetMs, 10169.432);
  assert.equal(summary.maxNodeName, "s1u-20");
  assert.equal(summary.p95OffsetMs, 10169.432);

  const empty = summarizeFleetClock([]);
  assert.equal(empty.sampleCount, 0);
  assert.equal(empty.p95OffsetMs, undefined);
  assert.equal(empty.maxOffsetMs, undefined);
});

function makeRobotNode({
  name,
  place,
  phase = "Online",
  holder = "rlark",
  power = "ready",
  claim = "",
  inUse = false,
  cameras = undefined,
  clockReport = undefined,
  clockState = "locked",
  powerAnnotation = undefined,
}) {
  const labels = {
    "rlark.io/robot-model": "s1u",
    "rlark.io/robot-holder": holder,
    "rlark.io/power-state": power,
    ...(place ? { "rlark.io/place": place } : {}),
    ...(claim ? { "rlark.io/robot-claim": claim } : {}),
    ...(inUse ? { "rlark.io/in-use": "true" } : {}),
    ...(clockState ? { [CLOCK_STATE_LABEL]: clockState } : {}),
  };
  const annotations = {
    ...(cameras ? { "rlark.io/cameras": JSON.stringify(cameras) } : {}),
    ...(clockReport ? { [CLOCK_REPORT_ANNOTATION]: JSON.stringify(clockReport) } : {}),
    ...(powerAnnotation ? { "rlark.io/power": JSON.stringify(powerAnnotation) } : {}),
  };
  return {
    apiVersion: "rlinf.io/v1alpha1",
    kind: "Node",
    metadata: { name, namespace: "rlark-robot-s1u-01", labels, annotations },
    spec: { displayName: name.replace("-", "_") },
    status: { phase },
  };
}

test("buildFleetOverview groups robots into 4 quadrants, anomalies, clusters and jobs", () => {
  const nodes = [
    makeRobotNode({
      name: "s1u-070",
      place: "070",
      power: "fault",
      powerAnnotation: { errors: ["12230400"] },
      clockReport: { offset_ms: 0.005 },
    }),
    makeRobotNode({
      name: "s1u-082",
      place: "082",
      phase: "Offline",
      power: "unknown",
      clockState: "slewing",
      clockReport: { offset_ms: -10169.432, round_trip_ms: 2.442, frequency_ppm: 500 },
    }),
    makeRobotNode({
      name: "s1u-133",
      place: "133",
      cameras: { state: "stuck", cameras: {}, updated_at: 1 },
      clockReport: { offset_ms: 0.152 },
    }),
    makeRobotNode({
      name: "s1u-012",
      place: "3-2",
      claim: "run-123",
      inUse: true,
      clockReport: { offset_ms: -0.075 },
    }),
    makeRobotNode({
      name: "s1u-291",
      place: "291",
      clockReport: { offset_ms: -0.05 },
    }),
    makeRobotNode({
      name: "s1u-029",
      place: "029",
      holder: "vendor",
      phase: "Offline",
      clockState: "",
    }),
    {
      apiVersion: "rlinf.io/v1alpha1",
      kind: "Node",
      metadata: { name: "gpu-offline-1", namespace: "rlark-baidu-5090", labels: { "rlark.io/node-category": "gpu" } },
      spec: {},
      status: { phase: "Offline" },
    },
  ];

  const clusters = [
    {
      id: "rlark-robot-s1u-01",
      name: "东莞数据标注中心S1U集群",
      type: "robot",
      phase: "Online",
      totalNodes: 4,
      onlineNodes: 4,
      readyNodes: 3,
      runningJobs: 1,
    },
    {
      id: "rlark-baidu-5090",
      name: "百度云GPU集群",
      type: "gpu",
      phase: "Delisted",
      totalNodes: 2,
      onlineNodes: 0,
      readyNodes: 0,
      runningJobs: 0,
    },
  ];

  const jobs = [
    {
      metadata: {
        name: "jo-1",
        creationTimestamp: "2026-12-30T06:41:11Z",
        annotations: { "rlark.io/display-name": "llm_rollout", "rlark.io/submitted-by": "alexfu" },
      },
      spec: { suspended: false },
      status: { phase: "Running" },
    },
    {
      metadata: { name: "jo-2", creationTimestamp: "2026-12-30T05:00:00Z" },
      spec: {},
      status: { phase: "Failed" },
    },
  ];

  const summary = buildFleetOverview(nodes, clusters, jobs, true);
  assert.equal(summary.totalRobots, 6);
  assert.equal(summary.onlineRobots, 4);
  assert.equal(summary.rlarkHeldCount, 5);
  assert.equal(summary.vendorHeldCount, 1);
  assert.equal(summary.groups.attention.length, 3);
  assert.equal(summary.groups.running.length, 1);
  assert.equal(summary.groups.idle.length, 1);
  assert.equal(summary.groups.other.length, 1);

  // s1u-070 (fault) & s1u-133 (stuck) come before s1u-082 (clock warn)
  assert.equal(summary.groups.attention[0].name, "s1u-070");
  assert.equal(summary.groups.attention[0].issue.text, "驱动 12230400");
  assert.equal(summary.groups.attention[1].name, "s1u-133");
  assert.equal(summary.groups.attention[1].issue.text, "相机卡死");
  assert.equal(summary.groups.attention[2].name, "s1u-082");
  assert.equal(summary.groups.attention[2].issue.text, "时钟 10.2s");

  // Anomaly table has 3 robots + 1 offline infra node
  assert.equal(summary.anomalies.length, 4);
  assert.equal(summary.anomalies[3].kind, "node");
  assert.equal(summary.anomalies[3].nodeName, "gpu-offline-1");

  // Delisted cluster localized, never raw English
  assert.equal(summary.clusters[1].phaseLabel, "已下架");
  assert.equal(summary.clusters[1].phaseTone, "muted");
  assert.equal(summary.unlistedNodeCount, 1);

  // Jobs summary
  assert.equal(summary.jobCounts.total, 2);
  assert.equal(summary.jobCounts.Running, 1);
  assert.equal(summary.jobCounts.Failed, 1);
  assert.equal(summary.recentJobs[0].name, "jo-1");
  assert.equal(summary.recentJobs[0].submittedBy, "alexfu");

  // Health pill parity
  const pill = computeFleetHealthPill(nodes, true);
  assert.deepEqual(pill, summary.healthPill);
  assert.equal(pill.label, "4/6 在线 · 3 需关注");
  assert.equal(pill.tone, "warn");

  // Navigation helpers match URL contract
  assert.equal(stationAlertPath(), "/admin/stations?alertOnly=1");
  assert.equal(
    stationRobotPath("rlark-robot-s1u-01", "s1u-082"),
    "/admin/stations?hardware=rlark-robot-s1u-01%2Fs1u-082",
  );
  assert.equal(stationRobotPath("", "s1u-082"), "/admin/stations?q=s1u-082");
});

test("buildFleetOverview joins nodes by cluster.agentNamespace and skips conflicted namespaces", () => {
  const nodes = [
    makeRobotNode({ name: "s1u-001", place: "1-1", phase: "Online" }),
    makeRobotNode({ name: "s1u-002", place: "1-2", phase: "Offline" }),
    {
      apiVersion: "rlinf.io/v1alpha1",
      kind: "Node",
      metadata: { name: "gpu-1", namespace: "rlark-gpu-a", labels: { "rlark.io/node-category": "gpu" } },
      spec: {},
      status: { phase: "Online" },
    },
    {
      apiVersion: "rlinf.io/v1alpha1",
      kind: "Node",
      metadata: { name: "orphan-1", namespace: "unlisted-ns", labels: { "rlark.io/node-category": "gpu" } },
      spec: {},
      status: { phase: "Offline" },
    },
  ];

  // Simulate raw clustersApi.list() payload without readyNodes/totalNodes/onlineNodes.
  const clusters = [
    { id: "c-robot", name: "S1U Cluster", agentNamespace: "rlark-robot-s1u-01", type: "robot", phase: "Downgraded" },
    { id: "c-gpu", name: "GPU A", agentNamespace: "rlark-gpu-a", type: "gpu", phase: "Online" },
    {
      id: "c-conflict",
      name: "Conflict Cluster",
      agentNamespace: "rlark-gpu-a",
      agentNamespaceConflict: true,
      type: "gpu",
      phase: "Downgraded",
    },
  ];

  const summary = buildFleetOverview(nodes, clusters, [], true);
  assert.equal(summary.clusters[0].readyNodes, 1);
  assert.equal(summary.clusters[0].totalNodes, 2);
  assert.equal(summary.clusters[1].readyNodes, 1);
  assert.equal(summary.clusters[1].totalNodes, 1);
  assert.equal(summary.clusters[2].readyNodes, 0);
  assert.equal(summary.clusters[2].totalNodes, 0);
  assert.equal(summary.readyClusterNodes, 2);
  assert.equal(summary.totalClusterNodes, 3);
  assert.equal(summary.unlistedNodeCount, 1);
});

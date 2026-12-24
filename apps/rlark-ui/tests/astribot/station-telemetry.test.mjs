import assert from "node:assert/strict";
import test from "node:test";
import { stationTelemetryPaths, stationTelemetrySample } from "../../dist/test/astribot/lib/stationTelemetry.js";
import { buildStationOverview, stationClusterLabels, stationNodeRoutes } from "../../dist/test/astribot/lib/stationOverview.js";
import { recentTrendSamples, recordStationTrends, stationSegmentTrend, stationTrendPlot } from "../../dist/test/astribot/lib/stationTrends.js";

import { buildStationRouteGraph, stationGraphLink } from "../../dist/test/astribot/lib/stationRouteGraph.js";

const now = Date.parse("2026-12-03T12:00:00Z");
const time = new Date(now).toISOString();
function enrolled(name, clusterID, site, tunnelAddress, observation = {}) {
  return { metadata: { name, namespace: clusterID }, spec: { clusterID, nodeUID: "native-" + name },
    status: { phase: "Enrolled", site, tunnelAddress, observation: { nodeUID: "native-" + name, reportedAt: time, ...observation } } };
}

test("joins Station RTT and tunnel bytes only on an unambiguous enrolled peer", () => {
  const from = enrolled("robot", "a", "local", "10.0.0.1", {
    probes: [{ target: "10.0.0.2", ok: true, rttMs: 0, responseUs: 418 }, { target: "10.0.0.3", ok: false }],
    wireguard: { peers: [{ name: "b/hub", receivedBytes: 256, sentBytes: 0 }] },
  });
  const hub = enrolled("hub", "b", "remote", "10.0.0.2/32");
  const local = enrolled("local", "a", "local", "10.0.0.3");
  const rows = stationTelemetryPaths([from, hub, local], now);
  assert.equal(rows.length, 2);
  assert.equal(rows[0].destination, "b/hub");
  assert.equal(rows[0].scope, "cross");
  assert.equal(rows[0].responseUs, 418);
  assert.equal(rows[0].connectMs, 0);
  assert.equal(rows[0].receivedBytes, 256);
  assert.equal(rows[0].sentBytes, 0);
  assert.equal(rows[1].scope, "same");
  assert.equal(rows[1].connected, false);
  assert.equal(rows[1].responseUs, undefined);
  const ambiguous = stationTelemetryPaths([from, hub, local, enrolled("duplicate", "c", "remote", "10.0.0.2")], now + 121_000);
  assert.equal(ambiguous[0].responseUs, undefined);
  assert.equal(ambiguous.find((row) => row.destination === "10.0.0.2").stale, true);
  from.status.observation.nodeUID = "replacement";
  assert.deepEqual(stationTelemetryPaths([from, hub, local], now), []);
});

test("calculates per-report upload and download increments and fences resets", () => {
  const peer = enrolled("hub", "b", "remote", "10.0.0.2");
  const source = (stamp, bootTime, receivedBytes, sentBytes) => enrolled("robot", "a", "local", "10.0.0.1", {
    reportedAt: new Date(stamp).toISOString(), bootTime,
    wireguard: { interface: "st-wg0", peers: [{ name: "b/hub", receivedBytes, sentBytes }] },
  });
  const read = (stamp, boot, rx, tx) => stationTelemetryPaths([source(stamp, boot, rx, tx), peer], stamp);
  const initial = read(now, "first-boot", 800, 1000);
  const next = read(now + 30_000, "first-boot", 950, 1000);
  const [delta] = stationTelemetrySample(initial, next);
  assert.equal(delta.receivedDelta, 150);
  assert.equal(delta.sentDelta, 0);
  assert.equal(delta.sampleSeconds, 30);
  assert.equal(stationTelemetrySample([delta], next)[0].sampleSeconds, 30);
  assert.equal(stationTelemetrySample(next, read(now + 60_000, "first-boot", 30, 1400))[0].sentDelta, undefined);
  assert.equal(stationTelemetrySample(next, read(now + 60_000, "new-boot", 1500, 1600))[0].receivedDelta, undefined);
  assert.equal(stationTelemetrySample(next, read(now + 160_000, "first-boot", 1500, 1600))[0].receivedDelta, undefined);
});

function routeFixture() {
  const robot = enrolled("robot", "robots", "lab", "10.0.0.1", {
    identity: { category: "Robot" },
    probes: [{ target: "10.0.0.2", ok: true, responseUs: 2750 }, { target: "10.0.0.4", ok: false }],
    wireguard: { peers: [{ name: "robots/hub", latestHandshake: time, sentBytes: 1024, receivedBytes: 2048 }] },
  });
  robot.status.relay = "robots/hub";
  const second = enrolled("robot-2", "robots", "lab", "10.0.0.6", { identity: { category: "Robot" } });
  second.status.relay = "robots/hub";
  const hub = enrolled("hub", "robots", "lab", "10.0.0.2", {
    probes: [{ target: "10.0.0.3", ok: true, responseUs: 37_500 }],
    wireguard: { peers: [{ name: "baidu/baidu-01", sentBytes: 5000 }, { name: "robots/robot-2" }] },
  });
  hub.status.role = "Hub";
  const baidu = enrolled("baidu-01", "baidu", "baidu", "10.0.0.3");
  const dg = enrolled("dev-01", "dev", "dongguan", "10.0.0.4");
  const sz = enrolled("sz-01", "sz", "shenzhen", "10.0.0.5");
  return { robot, hub, baidu, members: [robot, second, hub, baidu, dg, sz] };
}

function routesFromRobot(members) {
  const model = buildStationOverview(members, stationTelemetryPaths(members, now));
  const source = model.sources.find((member) => member.id === "robots/robot");
  return new Map(stationNodeRoutes(model, source).map((route) => [route.target.id, route]));
}

test("lists every enrolled destination and retains each measured hop and its own metrics", () => {
  const { members } = routeFixture();
  delete members.find((item) => item.metadata.name === "sz-01").status.observation;
  const routes = routesFromRobot(members);
  assert.deepEqual([...routes.keys()].sort(), ["baidu/baidu-01", "dev/dev-01", "robots/hub", "robots/robot-2", "sz/sz-01"]);
  const direct = routes.get("robots/hub");
  assert.equal(direct.kind, "direct");
  assert.equal(direct.probe.responseUs, 2750);
  assert.equal(direct.segments[0].path.latestHandshake, time);
  assert.equal(direct.segments[0].path.receivedBytes, 2048);
  const cloud = routes.get("baidu/baidu-01");
  assert.equal(cloud.kind, "relay");
  assert.equal(cloud.probe, undefined);
  assert.deepEqual(cloud.segments.map(({ source, target }) => [source.node, target.node]), [["robot", "hub"], ["hub", "baidu-01"]]);
  assert.deepEqual(cloud.segments.map(({ path }) => path.responseUs), [2750, 37500]);
  assert.deepEqual(cloud.segments.map(({ path }) => path.sentBytes), [1024, 5000]);
  const local = routes.get("robots/robot-2");
  assert.equal(local.kind, "relay");
  assert.equal(local.segments[1].path.wireguardPeer, true);
  assert.equal(local.segments[1].path.receivedBytes, undefined);
});

test("keeps probe-only, stale and unobserved relay evidence distinct from a fresh WireGuard path", () => {
  const { robot, hub, members } = routeFixture();
  delete hub.status.observation.wireguard;
  let routes = routesFromRobot(members);
  const cloud = routes.get("baidu/baidu-01");
  assert.equal(cloud.kind, "partial");
  assert.equal(cloud.segments[1].path.wireguardPeer, undefined);
  assert.equal(cloud.probe, undefined);
  assert.equal(routes.get("dev/dev-01").probe.connected, false);
  robot.status.observation.reportedAt = new Date(now - 121_000).toISOString();
  routes = routesFromRobot(members);
  const stale = routes.get("robots/hub");
  assert.equal(stale.kind, "unknown");
  assert.equal(stale.segments[0].path.stale, true);
  assert.equal(routes.get("baidu/baidu-01").kind, "unknown");
  assert.equal(routes.get("sz/sz-01").segments.length, 0);
});

test("does not pick an arbitrary route when two declared relays have both peer reports", () => {
  const { robot, baidu, members } = routeFixture();
  const cloudHub = enrolled("hub", "baidu", "baidu", "10.0.0.8", {
    wireguard: { peers: [{ name: "baidu/baidu-01" }] },
  });
  cloudHub.status.role = "Hub";
  baidu.status.relay = "baidu/hub";
  robot.status.observation.wireguard.peers.push({ name: "baidu/hub" });
  members.push(cloudHub);
  const routes = routesFromRobot(members);
  assert.equal(routes.get("baidu/baidu-01").kind, "unknown");
  assert.equal(routes.get("baidu/baidu-01").segments.length, 0);
});

test("topology shares one gateway hop across direct and relayed destinations", () => {
  const { members } = routeFixture();
  const model = buildStationOverview(members, stationTelemetryPaths(members, now));
  const source = model.members.get("robots/robot");
  const byTarget = routesFromRobot(members);
  const routes = ["robots/hub", "baidu/baidu-01", "robots/robot-2"].map((id) => byTarget.get(id));
  const graph = buildStationRouteGraph(routes);
  assert.deepEqual(graph.relays.map(({ id }) => id), ["robots/hub"]);
  assert.equal(graph.edges.size, 3);
  const firstHop = graph.edges.get(JSON.stringify([source.id, "robots/hub"]));
  assert.deepEqual([...firstHop.destinations], routes.map(({ target }) => target.id));
  const unseen = byTarget.get("sz/sz-01").segments[1];
  assert.equal(stationGraphLink(unseen, false).tone, "unknown");
  assert.equal(stationGraphLink(unseen, false).movingOut, false);
});

test("topology animates only the directions with a fresh nonzero traffic sample", () => {
  const { members } = routeFixture();
  const [segment] = routesFromRobot(members).get("robots/hub").segments;
  const sampled = { ...segment, path: { ...segment.path, sentDelta: 0, receivedDelta: 600, sampleSeconds: 30 } };
  assert.deepEqual(stationGraphLink(sampled, false), { tone: "peer", upload: 0, download: 20, responseUs: 2750, movingOut: false, movingIn: true });
  assert.deepEqual(stationGraphLink(sampled, true), { tone: "peer", upload: 0, download: 20, responseUs: 2750, movingOut: false, movingIn: false });
  const failed = { ...sampled, path: { ...sampled.path, connected: false } };
  assert.deepEqual(stationGraphLink(failed, false), { tone: "failed", upload: 0, download: 20, responseUs: undefined, movingOut: false, movingIn: true });
  sampled.path.stale = true;
  assert.deepEqual(stationGraphLink(sampled, false), { tone: "stale", upload: undefined, download: undefined, responseUs: undefined, movingOut: false, movingIn: false });
});

test("looks up the cluster list display name by cluster ID and retains all names in shared sites", () => {
  const { members } = routeFixture();
  const model = buildStationOverview(members, []);
  const labels = stationClusterLabels([{ id: "robots", name: "机器人主集群" }, { id: "dev", name: "东莞开发集群" }],
    [...model.nodes, { cluster: "backup", site: "lab" }]);
  assert.equal(labels.cluster("dev"), "东莞开发集群");
  assert.equal(labels.site("lab"), "机器人主集群 / backup");
  assert.equal(labels.site("baidu"), "baidu");
});

test("keeps real time-stamped segment samples for five minutes without duplicating reports", () => {
  const { members } = routeFixture();
  const segment = routesFromRobot(members).get("robots/hub").segments[0].path;
  const points = (history) => stationSegmentTrend(history, segment.source, segment.destination);
  const first = recordStationTrends(undefined, [segment], now);
  assert.deepEqual(points(first), [{ time: now, rtt: 2.75, upload: undefined, download: undefined }]);
  const duplicate = recordStationTrends(first, [segment], now + 20_000);
  assert.deepEqual(points(duplicate), points(first));
  const update = { ...segment, observedAt: new Date(now + 30_000).toISOString(), sentDelta: 0, receivedDelta: 600, sampleSeconds: 30 };
  const sampled = recordStationTrends(duplicate, [update], now + 30_000);
  assert.deepEqual(points(sampled).at(-1), { time: now + 30_000, rtt: 2.75, upload: 0, download: 20 });
  assert.deepEqual(points(recordStationTrends(sampled, [], now + 301_000)), [points(sampled).at(-1)]);
  assert.deepEqual(points(recordStationTrends(sampled, [], now + 331_000)), []);
  const restarted = { ...update, counterIdentity: "different boot", observedAt: new Date(now + 60_000).toISOString(), sentDelta: undefined, receivedDelta: undefined };
  assert.deepEqual(points(recordStationTrends(sampled, [restarted], now + 60_000)),
    [{ time: now + 60_000, rtt: 2.75, upload: undefined, download: undefined }]);
});

test("a sample older than five minutes or later than now is not plotted", () => {
  const samples = [-300_001, -300_000, 0, 1].map((offset) => ({ time: now + offset, rtt: 2 }));
  assert.deepEqual(recentTrendSamples(samples, now).map(({ time }) => time - now), [-300_000, 0]);
});

test("leaves gaps for missing segment metrics and discontinuous report times", () => {
  const samples = [
    { time: now - 290_000, rtt: 2 }, { time: now - 260_000, rtt: 3 },
    { time: now - 230_000, upload: 10 }, { time: now - 200_000, rtt: 4 },
    { time: now - 100_000, rtt: 5 },
  ];
  const rtt = stationTrendPlot(samples, "rtt", now);
  assert.equal(rtt.points.length, 4);
  assert.equal((rtt.path.match(/M/g) ?? []).length, 3);
  assert.equal((rtt.path.match(/L/g) ?? []).length, 1);
  assert.deepEqual(stationTrendPlot(samples, "download", now), { path: "", points: [] });
});

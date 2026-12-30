import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { build } from "vite";

const pages = fileURLToPath(new URL("../../src/astribot/pages/", import.meta.url));
const outDir = fileURLToPath(new URL("../../dist/test/network-empty-state", import.meta.url));

await build({
  configFile: false,
  logLevel: "silent",
  publicDir: false,
  esbuild: { jsx: "automatic" },
  build: {
    ssr: true,
    outDir,
    rollupOptions: {
      input: {
        fallback: `${pages}network-observability/StationSiteFallback.tsx`,
        infra: `${pages}ClusterInfraSummary.tsx`,
      },
      output: { entryFileNames: "[name].js" },
    },
  },
});

const {
  StationSiteFallback,
  buildSiteFallbackModel,
  summarizeUnreachablePairs,
} = await import(`${outDir}/fallback.js`);
const { formatClusterPhase } = await import(`${outDir}/infra.js`);

const liveLikeNetwork = {
  resourceVersion: "rv-1",
  generation: 1,
  registeredNodes: 62,
  onlineNodes: 47,
  sites: [
    { name: "lab", clusters: ["rlark-robot-s1u-01"], reaches: ["dongguan", "dongguan-encode"], mesh: true, relay: "", discoveryEnabled: true },
    { name: "dongguan", clusters: ["rlark-dongguan-dev"], reaches: ["dongguan-encode", "lab"], mesh: true, relay: "", discoveryEnabled: false },
    { name: "dongguan-encode", clusters: ["rlark-dongguan-encode"], reaches: ["dongguan", "lab"], mesh: true, relay: "", discoveryEnabled: false },
    { name: "ksyun", clusters: ["rlark-ksyun-gpu"], reaches: [], mesh: true, relay: "rlark-ksyun-gpu/10-0-2-57", discoveryEnabled: false },
    { name: "shenzhen", clusters: ["rlark-shenzhen-gpu"], reaches: [], mesh: true, relay: "rlark-ksyun-gpu/10-0-2-57", discoveryEnabled: false },
    { name: "baidu", clusters: ["rlark-baidu-5090"], reaches: [], mesh: true, relay: "", discoveryEnabled: false },
    { name: "payton", clusters: ["rlark-payton-gpu"], reaches: [], mesh: true, relay: "", discoveryEnabled: false },
    { name: "konbi", clusters: ["rlark-konbi-gpu"], reaches: [], mesh: true, relay: "", discoveryEnabled: false },
  ],
  members: [
    { clusterID: "rlark-robot-s1u-01", nodeName: "server008", site: "lab", role: "Hub", address: "10.254.240.1" },
    { clusterID: "rlark-ksyun-gpu", nodeName: "10-0-2-57", site: "ksyun", role: "Hub", address: "10.254.240.2" },
  ],
  nodeClasses: [],
  unreachableCount: 32,
  unreachableTop: [
    { pair: "rlark-baidu-5090 → rlark-robot-s1u-01", count: 8 },
    { pair: "rlark-dongguan-encode → rlark-baidu-5090", count: 6 },
  ],
  status: {
    observedGeneration: 1,
    members: 14,
    unreachable: [],
    conditions: [
      { type: "FullyConnected", status: "False", reason: "UnreachablePairs", message: "887 ordered pairs of members have no path" },
    ],
  },
};

test("summarizeUnreachablePairs aggregates node-level entries into sorted cluster pairs", () => {
  const rows = summarizeUnreachablePairs([
    "rlark-baidu-5090/n1 -> rlark-robot-s1u-01/s1",
    "rlark-baidu-5090/n2 → rlark-robot-s1u-01/s2",
    "rlark-dongguan-dev/d1 -> rlark-ksyun-gpu/k1",
  ]);
  assert.deepEqual(rows, [
    { pair: "rlark-baidu-5090 → rlark-robot-s1u-01", count: 2 },
    { pair: "rlark-dongguan-dev → rlark-ksyun-gpu", count: 1 },
  ]);
  assert.deepEqual(
    summarizeUnreachablePairs(["a/1 -> b/2", "c/3 -> d/4"], "a"),
    [{ pair: "a → b", count: 1 }],
  );
});

test("buildSiteFallbackModel falls back to stationMembers when siteNetwork is unavailable", () => {
  const model = buildSiteFallbackModel({
    siteNetwork: null,
    stationMembers: [
      { id: "c1/n1", node: "n1", cluster: "c1", site: "lab", robot: false, hub: true },
      { id: "c2/n2", node: "n2", cluster: "c2", site: "cloud", robot: false, hub: false },
    ],
    configuredProbes: 0,
    pathCount: 0,
  });
  assert.equal(model.sites.length, 2);
  assert.equal(model.members.length, 2);
  assert.equal(model.registeredNodes, 2);
  assert.equal(model.onlineNodes, 2);
  assert.equal(model.unreachableCount, 0);
  assert.equal(model.members[0].role, "Hub");
});

test("StationSiteFallback renders banner, 4 KPIs, Mesh/Relay SVG topology, members and unreachable pairs", () => {
  const html = renderToStaticMarkup(React.createElement(StationSiteFallback, {
    zh: true,
    stationMembers: [],
    siteNetwork: liveLikeNetwork,
    configuredProbes: 0,
    pathCount: 0,
  }));
  assert.match(html, /configuredProbes = 0/);
  assert.match(html, /paths = 0/);
  assert.match(html, /观测注册节点/);
  assert.match(html, /声明站点/);
  assert.match(html, /已配置业务探针/);
  assert.match(html, /不可达条件/);
  assert.match(html, /887 ordered pairs of members have no path/);
  assert.match(html, /<line\b/);
  assert.match(html, />Relay</);
  assert.match(html, />Mesh</);
  assert.match(html, /server008/);
  assert.match(html, /rlark-baidu-5090 → rlark-robot-s1u-01/);
  assert.match(html, /自动发现/);
});

test("StationSiteFallback renders empty state cleanly when no sites or members exist", () => {
  const html = renderToStaticMarkup(React.createElement(StationSiteFallback, {
    zh: false,
    stationMembers: [],
    siteNetwork: null,
    configuredProbes: 0,
    pathCount: 0,
  }));
  assert.match(html, /No declared sites/);
  assert.match(html, /No core network members/);
  assert.match(html, /All declared site members are reachable/);
});

test("formatClusterPhase localizes Delisted as 已下线 in Chinese", () => {
  assert.equal(formatClusterPhase("Delisted", true), "已下线");
  assert.equal(formatClusterPhase("Delisted", false), "Delisted");
  assert.equal(formatClusterPhase("Online", true), "在线");
  assert.equal(formatClusterPhase("Downgraded", true), "服务降级");
});

test("StationTelemetry keeps StationMap for real paths and uses StationSiteFallback when empty", async () => {
  const [telemetry, mapCss, fallbackCss, infraCss] = await Promise.all([
    readFile(new URL("../../src/astribot/pages/network-observability/StationTelemetry.tsx", import.meta.url), "utf8"),
    readFile(new URL("../../src/astribot/pages/network-observability/station-map.css", import.meta.url), "utf8"),
    readFile(new URL("../../src/astribot/pages/network-observability/StationSiteFallback.css", import.meta.url), "utf8"),
    readFile(new URL("../../src/astribot/pages/ClusterInfraSummary.css", import.meta.url), "utf8"),
  ]);
  assert.match(telemetry, /<StationSiteFallback/);
  assert.match(telemetry, /<StationMap/);
  assert.match(telemetry, /<StationOverview/);
  assert.match(telemetry, /configuredProbes !== 0/);
  assert.doesNotMatch(mapCss, /#edf4f7|#156b9c|#137c68|#a7354d/i);
  assert.doesNotMatch(fallbackCss + infraCss, /#fff(?:fff)?\b|#f[0-9a-f]{5}\b/i);
});

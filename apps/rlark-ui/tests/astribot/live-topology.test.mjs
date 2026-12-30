import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { fitLabel, textWidth } from "../../dist/test/astribot/pages/network-observability/fitLabel.js";

test("labels stay within the box width", () => {
  const fitted = fitLabel("n".repeat(80), 40, 12);
  assert.match(fitted, /…$/);
  assert.ok(textWidth(fitted, 12) <= 40);
  assert.equal(fitLabel("node-1", 112, 12), "node-1");
});

test("Station is the only page topology and stays reachable when Pod metrics are disabled", async () => {
  const [page, podMetrics, admin, canvasStyles, theme] = await Promise.all([
    readFile(
      new URL("../../src/astribot/network-observability/NetworkObservabilityPage.tsx", import.meta.url),
      "utf8",
    ),
    readFile(
      new URL("../../src/astribot/network-observability/PodMetrics.tsx", import.meta.url),
      "utf8",
    ),
    readFile(new URL("../../src/admin/AdminApp.tsx", import.meta.url), "utf8"),
    readFile(
      new URL(
        "../../src/astribot/pages/network-observability/station-map-canvas.css",
        import.meta.url,
      ),
      "utf8",
    ),
    readFile(
      new URL("../../src/astribot/theme-overlay.css", import.meta.url),
      "utf8",
    ),
  ]);
  assert.equal((page.match(/<StationTelemetry\b/g) ?? []).length, 2);
  assert.doesNotMatch(page + podMetrics, /<LiveTopology|<RegistryTopologyView|<Topology|netobs-topology-heading/);
  assert.match(page, /<PodMetrics/);
  assert.match(podMetrics, /<PathDetail/);
  assert.match(page, /retryAfterDisabled/);
  assert.match(canvasStyles, /station-map-port/);
  assert.match(page, /if \(state\.disabled\)/);
  assert.match(page, /page-content resource-page network-observability-page/);
  assert.doesNotMatch(page + podMetrics, /mockBackend|NETWORK_OBS_V1ALPHA1/);
  assert.doesNotMatch(admin, /setNetworkObsDisabled|networkObservabilityApi/);
  assert.match(canvasStyles, /prefers-reduced-motion:\s*reduce/);
  assert.match(canvasStyles, /animation-play-state:\s*paused/);
  assert.match(theme, /--bg:\s*#fafafa/);
  assert.match(theme, /--bg:\s*#0d0d12/);
  assert.match(theme, /--surface:\s*#181820/);
  assert.match(theme, /--accent-solid:\s*#7746ff/);
  assert.match(theme, /--accent:\s*#b7a6ff/);
  assert.match(theme, /--danger:\s*#f87171/);
  assert.match(theme, /--warning:\s*#fbbf24/);
});

test("Station link labels paint above the hit areas of crossing wires", async () => {
  const source = await readFile(
    new URL("../../src/astribot/pages/network-observability/StationMapCanvas.tsx", import.meta.url),
    "utf8",
  );
  const wire = source.lastIndexOf('className="station-map-hit"');
  const label = source.indexOf('className="station-map-link"');
  assert.ok(wire >= 0 && label > wire);
  assert.match(source.slice(label), /role="button"/);
  const drawnWires = source.indexOf("<LinkWire");
  const drawnLabels = source.indexOf("<LinkLabel");
  assert.ok(drawnWires >= 0 && drawnLabels > drawnWires);
});

test("site drill-down expands after the global topology with independent traffic directions", async () => {
  const directory = "../../src/astribot/pages/network-observability/";
  const [map, flows, styles] = await Promise.all(
    ["StationMap.tsx", "StationNodeFlows.tsx", "station-site-network.css"].map(
      (file) => readFile(new URL(directory + file, import.meta.url), "utf8"),
    ),
  );
  const topology = map.indexOf("<StationMapCanvas");
  const drillDown = map.indexOf("<StationSiteNetwork");
  assert.ok(topology >= 0 && drillDown > topology);
  assert.doesNotMatch(map, /data-site-open/);
  assert.doesNotMatch(styles, /data-site-open/);
  assert.match(flows, /\["inbound", "outbound"\]/);
  assert.match(flows, /reverse: !outgoing/);
});

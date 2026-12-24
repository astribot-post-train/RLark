import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { shouldShowRegistryFallback } from "../../dist/test/astribot/lib/networkObservability.js";
import { fitLabel, textWidth } from "../../dist/test/astribot/pages/network-observability/model.js";

test("registry fallback follows disabled 404 and ignores 401 and 403", () => {
  assert.equal(
    shouldShowRegistryFallback({ disabled: true, errorStatus: null }),
    true,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: true, errorStatus: 404 }),
    true,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: false, errorStatus: null }),
    false,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: false, errorStatus: 401 }),
    false,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: false, errorStatus: 403 }),
    false,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: true, errorStatus: 401 }),
    false,
  );
  assert.equal(
    shouldShowRegistryFallback({ disabled: true, errorStatus: 403 }),
    false,
  );
});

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
  assert.match(page, /shouldShowRegistryFallback/);
  assert.match(page, /page-content resource-page network-observability-page/);
  assert.doesNotMatch(page + podMetrics, /mockBackend|NETWORK_OBS_V1ALPHA1/);
  assert.doesNotMatch(admin, /setNetworkObsDisabled|networkObservabilityApi/);
  assert.match(canvasStyles, /prefers-reduced-motion:\s*reduce/);
  assert.match(canvasStyles, /animation-play-state:\s*paused/);
  assert.match(theme, /--canvas:\s*#f7f7f5/);
  assert.match(theme, /#root \.theme-dark \{[\s\S]*--canvas:\s*#0b1320/);
  assert.match(theme, /#root \.theme-dark \{[\s\S]*--panel:\s*#152233/);
  assert.match(theme, /#root \.theme-dark \{[\s\S]*--blue:\s*#7ee8d4/);
  assert.match(theme, /#root \.theme-dark \{[\s\S]*--blue-bg:\s*#143840/);
  assert.match(theme, /--red:\s*#ff8d9c/);
  assert.match(theme, /--orange:\s*#f0c27a/);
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
  const [map, site, styles] = await Promise.all(
    ["StationMap.tsx", "StationSiteNetwork.tsx", "station-site-network.css"].map(
      (file) => readFile(new URL(directory + file, import.meta.url), "utf8"),
    ),
  );
  const topology = map.indexOf("<StationMapCanvas");
  const drillDown = map.indexOf("<StationSiteNetwork");
  assert.ok(topology >= 0 && drillDown > topology);
  assert.doesNotMatch(map, /data-site-open/);
  assert.doesNotMatch(styles, /data-site-open/);
  assert.match(site, /\["inbound", "outbound"\]/);
  assert.match(site, /reverse: !outgoing/);
});

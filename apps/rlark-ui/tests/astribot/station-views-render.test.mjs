import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { build } from "vite";
import { extractStationMeta } from "../../dist/test/astribot/lib/stationFleet.js";

const pages = fileURLToPath(new URL("../../src/astribot/pages/", import.meta.url));
const outDir = fileURLToPath(new URL("../../dist/test/station-views", import.meta.url));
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
        table: `${pages}StationsTableView.tsx`,
        inspector: `${pages}network-observability/StationMapInspector.tsx`,
      },
      output: { entryFileNames: "[name].js" },
    },
  },
});
const { StationsTableView } = await import(`${outDir}/table.js`);
const { StationMapInspector } = await import(`${outDir}/inspector.js`);

function tableRow(state) {
  const item = {
    metadata: { namespace: "ns", name: "s1u-001" },
    labels: { "rlark.io/robot-model": "s1u", "rlark.io/power-state": "ready" },
    annotations: { "rlark.io/cameras": JSON.stringify({ state: "degraded", cameras: { head: { state: "stale" } } }) },
    spec: {},
    status: { node: { state } },
  };
  return renderToStaticMarkup(React.createElement(StationsTableView, {
    items: [item],
    metaByKey: new Map([["ns/s1u-001", extractStationMeta(item)]]),
    nodesByKey: {},
    chosen: new Set(),
    now: 0,
    zh: false,
    restartBusy: () => false,
    recheckKey: "",
  }));
}

test("the table shows an offline robot's power and cameras as offline, not as last reported", () => {
  const live = tableRow("Bound");
  assert.match(live, /is-actual is-ready">Running</);
  assert.match(live, /is-fault/);
  const offline = tableRow("Offline");
  assert.match(offline, /is-actual is-offline">Offline</);
  assert.doesNotMatch(offline, /Running|is-fault/);
});

test("the link list names the sites in the order of the other views", () => {
  const edge = { id: "a-b", from: "a", to: "b", tone: "good", paths: [] };
  const html = renderToStaticMarkup(React.createElement(StationMapInspector, {
    id: "map",
    zh: false,
    edges: [edge],
    observedLinks: [{ edge }],
    linkMetrics: new Map(),
    siteLabel: (key) => key,
    edgeSites: () => ["b", "a"],
    edgeLabel: () => "b ↔ a",
    rtt: () => "—",
  }));
  assert.match(html, /<span>b<\/span><span>a<\/span>/);
});

import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { build } from "vite";
import { stationCameraCells } from "../../dist/test/astribot/lib/stationCameras.js";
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
        guestCard: `${pages}GuestStationTile.tsx`,
        inspector: `${pages}network-observability/StationMapInspector.tsx`,
        mapIDs: `${pages}network-observability/stationMapIDs.ts`,
      },
      output: { entryFileNames: "[name].js" },
    },
  },
});
const { StationsTableView } = await import(`${outDir}/table.js`);
const { GuestStationTile } = await import(`${outDir}/guestCard.js`);
const { StationMapInspector } = await import(`${outDir}/inspector.js`);
const { stationMapIDs } = await import(`${outDir}/mapIDs.js`);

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

test("a robot that is not seen keeps no live state or picture of its last camera report", () => {
  const report = JSON.stringify({ state: "ok", cameras: { head: { state: "ok", fps: 30, age_seconds: 0.1 } } });
  const head = (state) => {
    const { badge, frames } = stationCameraCells({ spec: {}, status: { node: { state } }, annotations: { "rlark.io/cameras": report } }, false)
      .find(({ view }) => view === "head");
    return { badge, frames };
  };
  assert.equal(head("Bound").frames, true);
  assert.deepEqual(head("Offline"), { badge: "Offline", frames: false });
});

test("the link list names the sites in the order of the other views", () => {
  const link = { edge: { id: "a-b", from: "a", to: "b", tone: "good", paths: [] }, sites: ["b", "a"], label: "b ↔ a" };
  const html = renderToStaticMarkup(React.createElement(StationMapInspector, {
    ids: stationMapIDs("map"),
    zh: false,
    links: [link],
    selection: {},
    siteLabel: (site) => site,
  }));
  assert.match(html, /<span>b<\/span><span>a<\/span>/);
});

test("a calibrated robot's card says so with the day on hover, muted while it is offline", () => {
  globalThis.document = { hidden: false };
  const card = (labels, state) => renderToStaticMarkup(React.createElement(GuestStationTile, {
    card: {
      station: { metadata: { name: "s1u-001", namespace: "ns" }, spec: { nodeUID: "uid" }, status: { node: { state } } },
      node: { metadata: { name: "s1u-001" } },
      labels: { "rlark.io/node-category": "robot", "rlark.io/robot-place": "2-3", ...labels },
      zh: false, expanded: false, chosen: false, liveEnabled: false, fps: 10, power: { pending: false, press() {} },
    },
    guest: { mediaClient: {}, nodeUID: "uid" },
  }));
  const calibrated = { "rlark.io/calibrated": "2026-12-28" };
  const live = card(calibrated, "Bound");
  const offline = card(calibrated, "Offline");
  const never = card({}, "Bound");
  delete globalThis.document;
  assert.match(live, /is-good" title="Cameras calibrated on 2026-12-28">Calibrated</);
  assert.match(live, /<h3[^>]*><span[^>]*>2-3<\/span><\/h3>/);
  assert.match(offline, /is-muted" title="Cameras calibrated on 2026-12-28">Calibrated</);
  assert.doesNotMatch(never, /Calibrated/);
});

test("the robot operator's card has power, driver and the page's own buttons, and nothing of the administrator's", () => {
  globalThis.document = { hidden: false };
  const html = renderToStaticMarkup(React.createElement(GuestStationTile, {
    card: {
      station: { metadata: { name: "s1u-001", namespace: "ns" }, spec: { nodeUID: "uid" }, status: { node: { state: "Bound" } } },
      node: { metadata: { name: "s1u-001" } },
      labels: { "rlark.io/node-category": "robot", "rlark.io/power-state": "powered" },
      zh: false, expanded: false, chosen: false, liveEnabled: false, fps: 10, power: { pending: false, press() {} },
    },
    guest: { actions: React.createElement("b", null, "hold"), chooseDisabled: true, mediaClient: {}, nodeUID: "uid" },
  }));
  delete globalThis.document;
  assert.match(html, /aria-label="Power"[\s\S]*aria-label="Driver"[\s\S]*<b>hold<\/b>/);
  assert.match(html, /station-card-check"[^>]*disabled/);
  assert.doesNotMatch(html, /is-pose|is-call|robot-holder|station-tile-facts|station-tile-vendor|station-tile-recovery/);
});

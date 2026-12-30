import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import test from "node:test";
import { build } from "vite";

const read = (rel) => readFile(new URL(rel, import.meta.url), "utf8");
const panelEntry = fileURLToPath(new URL("../../src/astribot/pages/StationDetailPanel.tsx", import.meta.url));
const outDir = fileURLToPath(new URL("../../dist/test/stations-redesign", import.meta.url));
await build({
  configFile: false,
  logLevel: "silent",
  publicDir: false,
  esbuild: { jsx: "automatic" },
  build: {
    ssr: true,
    outDir,
    rollupOptions: {
      input: { panel: panelEntry },
      output: { entryFileNames: "[name].js" },
    },
  },
});
const { shortImageRef } = await import(`${outDir}/panel.js`);

test("shortImageRef formats image references as name@sha256:12chars", () => {
  assert.equal(
    shortImageRef("registry.rlark.internal:5443/rlark/s1u-robot@sha256:9a84f220ab631234567890abcdef"),
    "s1u-robot@sha256:9a84f220ab63",
  );
  assert.equal(
    shortImageRef("registry.rlark.internal:5443/fleet/robot@sha256:d2bb5825bcdf999999"),
    "robot@sha256:d2bb5825bcdf",
  );
  assert.equal(shortImageRef("registry:5443/fleet/device:v1.2.3"), "device:v1.2.3");
  assert.equal(shortImageRef(""), "");
  assert.equal(shortImageRef(undefined), "");
});

test("Stations toolbar collapses to 2 clean rows with Filters popover and hidden selection bar", async () => {
  const [stations, shared, tabs, filters, selBar] = await Promise.all([
    read("../../src/astribot/pages/Stations.tsx"),
    read("../../src/astribot/pages/StationsSharedView.tsx"),
    read("../../src/astribot/pages/StationsTabsRow.tsx"),
    read("../../src/astribot/pages/StationsFleetFilters.tsx"),
    read("../../src/astribot/pages/StationsSelectionBar.tsx"),
  ]);

  // Row 1 segmented status pills cover all 7 states + primary actions.
  for (const label of ["全部", "在线", "Run 占用", "需关注", "厂商托管", "离线", "冲突", "归还厂商", "AstriGuard 接管", "加入节点"]) {
    assert.ok(stations.includes(label), `Stations.tsx missing ${label}`);
  }
  assert.match(tabs, /stations-row1-right/);
  assert.match(tabs, /stations-primary-actions/);
  assert.match(tabs, /CardLiveToggle/);

  // Row 2 has search, cluster select, Filters popover, and Live/Stills toggle.
  assert.match(shared, /<StationsFleetFilters/);
  assert.match(shared, /<CardLiveToggle/);
  assert.match(filters, /stations-filter-popover/);
  assert.match(filters, /t\("筛选", "Filters"\)/);
  assert.match(filters, /stations-filter-count/);

  // Secondary buttons folded into Filters popover (no controls dropped).
  assert.match(stations, /filterExtras:/);
  for (const label of ["批量操作栏", "节点操作", "机器人型号"]) {
    assert.ok(stations.includes(label), `Stations.tsx missing secondary control ${label}`);
  }

  // Selection bar stays hidden until >=1 robot selected or batch mode toggled.
  assert.match(stations, /const showControls = selection\.chosen\.size > 0 \|\| batchMode/);
  assert.match(selBar, /showControls && \(/);

  // URL query param deep links synced on mount and popstate.
  assert.match(stations, /useUrlFilterSync/);
  assert.match(stations, /window\.addEventListener\("popstate", apply\)/);
  for (const param of ["alertOnly", "summary", "phase", "cluster", "power"]) {
    assert.ok(stations.includes(`params.get("${param}")`), `missing URL param ${param}`);
  }
});

test("Admin robot card renders clean preview, 2-line info dock, clockSync offset, and More menu", async () => {
  const [adminTile, tileActions, tileCss, dockCss] = await Promise.all([
    read("../../src/astribot/pages/AdminStationTile.tsx"),
    read("../../src/astribot/pages/AdminTileActions.tsx"),
    read("../../src/astribot/pages/StationTile.css"),
    read("../../src/astribot/pages/StationTileDock.css"),
  ]);

  // Clean preview badges + 4×LIVE pill without dark top gradient.
  assert.match(adminTile, /station-tile-corner-badge/);
  assert.match(adminTile, /station-tile-live-pill/);
  assert.match(adminTile, /4×LIVE/);
  assert.match(tileCss, /\.stations-page \.station-tile-corner-overlay/);
  assert.match(tileCss, /pointer-events:\s*none/);

  // Imports shared clockSync helpers (no duplicate parser).
  assert.match(adminTile, /from "\.\.\/lib\/clockSync"/);
  assert.match(adminTile, /readNodeClock/);
  assert.match(adminTile, /formatClockOffset/);
  assert.match(adminTile, /clockTone/);

  // Single-row bottom bar with holder switch, Stop, Details, and More popover.
  assert.match(adminTile, /station-tile-bar/);
  assert.match(adminTile, /<RobotHolderSwitch/);
  assert.match(adminTile, /<RobotStopButton/);
  assert.match(adminTile, /<StationExpander/);
  assert.match(tileActions, /station-tile-more-menu/);
  assert.match(tileActions, /t\("更多操作", "More"\)/);
  for (const action of ["期望回位", "整机重启", "重新检测", "重新接入", "厂商页面"]) {
    assert.ok(tileActions.includes(action), `More menu missing ${action}`);
  }
  assert.match(dockCss, /\.theme-dark \.stations-page \.station-tile-chip\.is-claim/);
});

test("StationDetailDialog is a wide centered 2-column modal with inline camera FPS, deduplicated identity, and short image digests", async () => {
  const [dialog, panel, header, detailCss, images, nodeCameras, stations, stationsCss] = await Promise.all([
    read("../../src/astribot/pages/StationDetailDialog.tsx"),
    read("../../src/astribot/pages/StationDetailPanel.tsx"),
    read("../../src/astribot/pages/StationDetailHeader.tsx"),
    read("../../src/astribot/pages/StationDetail.css"),
    read("../../src/astribot/pages/StationRunningImages.tsx"),
    read("../../src/astribot/components/NodeCameras.tsx"),
    read("../../src/astribot/pages/Stations.tsx"),
    read("../../src/astribot/pages/Stations.css"),
  ]);

  assert.match(dialog, /<dialog/);
  assert.match(dialog, /onCancel=\{cancel\}/);
  assert.match(dialog, /onBackdropClick/);
  assert.match(dialog, /station-toast-host/);
  assert.match(detailCss, /width:\s*min\(1440px,\s*calc\(100vw - 48px\)\)/);
  assert.match(detailCss, /margin:\s*auto/);
  assert.match(detailCss, /border-radius:\s*14px/);
  assert.match(detailCss, /width:\s*100vw/);
  assert.match(detailCss, /@keyframes station-modal-in/);
  assert.match(detailCss, /grid-template-columns:\s*minmax\(0,\s*1\.35fr\)\s*minmax\(360px,\s*0\.9fr\)/);
  assert.match(detailCss, /station-drawer-badge\.is-brand[\s\S]*?var\(--accent-soft\)/);
  assert.match(detailCss, /#root \.stations-page \.station-detail-dismiss span/);
  assert.match(detailCss, /\.station-drawer-card/);
  assert.match(header, /station-record-menu/);
  assert.match(header, /data-detail-title/);
  assert.match(header, /rlark\.io\/body-serial/);
  const selCss = await read("../../src/astribot/pages/StationsSelection.css");
  assert.match(selCss, /dialog\.station-detail-dialog\[open\]/);
  assert.match(panel, /StationDrawerIdentity/);
  assert.doesNotMatch(panel, /StationCameraFpsGrid/);
  assert.doesNotMatch(panel, /电源 \/ 期望/);
  assert.match(panel, /StationImageDigests/);
  assert.match(panel, /from "\.\.\/lib\/clockSync"/);
  assert.match(panel, /shortImageRef/);
  assert.match(images, /shortImageRef/);
  assert.match(nodeCameras, /node-camera-fps/);
  assert.match(nodeCameras, /\.toFixed\(1\)\}\s*fps/);
  // Live 114b4c5df parity: holder buttons visibly disabled until robots are selected.
  assert.match(stations, /disabled=\{holderPending \|\| nonePicked\}/);
  assert.match(stations, /先勾选机器人/);
  assert.match(stationsCss, /\.stations-holder-btn:disabled[\s\S]*?opacity:\s*0\.45[\s\S]*?cursor:\s*not-allowed/);
});

test("CameraWallView uses alert borders, clockSync footer metric, and safe filter selector", async () => {
  const [wall, wallCss] = await Promise.all([
    read("../../src/astribot/pages/CameraWallView.tsx"),
    read("../../src/astribot/pages/StationsWall.css"),
  ]);
  assert.match(wall, /from "\.\.\/lib\/clockSync"/);
  assert.match(wall, /stations-wall-badge/);
  assert.match(wall, /stations-wall-metric/);
  assert.match(wall, /querySelector\("\.stations-toolbar, \.stations-fleet-filters"\)/);
  assert.match(wallCss, /data-severity="1"/);
  assert.match(wallCss, /data-severity="2"/);
  assert.match(wallCss, /data-severity="3"/);
  assert.match(wallCss, /\.theme-dark \.stations-wall-badge\.is-claim/);
});

test("Stations keeps 5-column hall grid and surfaces vendor-returned robots for takeover", async () => {
  const [tileCss, bodyParts, stations, holderSwitch] = await Promise.all([
    read("../../src/astribot/pages/StationTile.css"),
    read("../../src/astribot/pages/StationsBodyParts.tsx"),
    read("../../src/astribot/pages/Stations.tsx"),
    read("../../src/astribot/components/RobotHolderSwitch.tsx"),
  ]);

  assert.doesNotMatch(tileCss, /repeat\(4,\s*minmax\(0,\s*1fr\)\)/);
  assert.match(tileCss, /\.station-tile\.is-admin-card\.is-vendor-held/);
  assert.match(bodyParts, /unplacedVendor/);
  assert.match(bodyParts, /stations-vendor-banner/);
  assert.match(bodyParts, /未上报工位/);
  assert.match(bodyParts, /可能已归还厂商/);
  assert.match(bodyParts, /onShowVendor/);
  assert.match(stations, /onShowVendor=\{\(\) =>/);
  assert.match(holderSwitch, /robot-holder-takeover/);
  assert.match(holderSwitch, /拉回/);
});

import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { ApiError } from "../dist/test/api.js";
import { stationsApi } from "../dist/test/astribot/api.js";
import { siteNetworkApi } from "../dist/test/astribot/siteNetworkApi.js";
import { parseAdminRoute } from "../dist/test/utils/route.js";
import { readStationCard } from "./read-station-card.mjs";

const publicNginx = await readFile(new URL("../../../astribot/release/rlark-ui.public-server.nginx.conf", import.meta.url), "utf8");
const stations = (await Promise.all([
  readFile(new URL("../src/astribot/pages/Stations.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationsPage.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/stationView.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationOverlays.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationsSelectionBar.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationsViewState.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationFilters.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationOverlays.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationsData.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/listAllStations.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/readAllPages.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useSiteNodes.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationAdmissions.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useRobotFleetToggles.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationFleet.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/stationFleetView.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/lib/stationKpis.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationActions.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationRecordActions.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationListParts.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/stationCardControls.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationsBodyParts.tsx", import.meta.url), "utf8"),
])).join("\n");
const card = await readStationCard();
const tileSource = async (...files) =>
  (await Promise.all(files.map((file) => readFile(new URL(`../src/astribot/pages/${file}`, import.meta.url), "utf8")))).join("\n");
const adminTile = await tileSource("AdminStationTile.tsx", "AdminTileActions.tsx");
const guestTile = await tileSource("GuestStationTile.tsx", "StationTile.tsx", "StationTileActions.tsx");
const holder = await readFile(new URL("../src/astribot/components/RobotHolderSwitch.tsx", import.meta.url), "utf8");
const guest = (await Promise.all([
  readFile(new URL("../src/astribot/station-operator/client.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/useOperatorCommands.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/GuestStationsPage.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/GuestStationCards.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/guestStation.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/operatorActions.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/useHoldHome.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/station-operator/main.tsx", import.meta.url), "utf8"),
])).join("\n");
const scan = await readFile(new URL("../src/astribot/components/DiscoveryScan.tsx", import.meta.url), "utf8");
const settings = (await Promise.all([
  readFile(new URL("../src/astribot/pages/SiteNetworkSettings.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/SiteTabs.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useSiteDrafts.ts", import.meta.url), "utf8"),
])).join("\n");
const apiSource = await readFile(new URL("../src/astribot/api.ts", import.meta.url), "utf8");

function storage() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

test("a direct open and refresh of scan settings stay on the administrator route", (t) => {
  assert.deepEqual(parseAdminRoute("/admin/stations/network"), { page: "stations", sub: "network" });
  globalThis.document = { querySelector: () => ({ content: "/rlark" }) };
  t.after(() => delete globalThis.document);
  assert.deepEqual(parseAdminRoute("/rlark/admin/stations/network"), { page: "stations", sub: "network" });
  assert.deepEqual(parseAdminRoute("/rlark/admin/stations/network/"), { page: "stations", sub: "network" });
  assert.ok(publicNginx.includes("location ~ ^/rlark/admin/(stations/network|jobs|iam)$ {"));
  assert.match(publicNginx, /auth_request \/_iam_admin_page;/);
  assert.match(publicNginx, /try_files \/index\.html =404;/);
  assert.match(settings, /role="tablist"/);
  assert.match(settings, /selectSite/);
  assert.match(settings, /设置已保存/);
  assert.match(settings, /role="alert"/);
});

test("scan selection, save, start and failure use existing site-network routes", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), method: init?.method ?? "GET", body: init?.body });
    if (String(input).endsWith("/scan") && init?.method === "POST") {
      return new Response(JSON.stringify({ message: "no hub" }), { status: 502, headers: { "Content-Type": "application/json" } });
    }
    return new Response(JSON.stringify({
      resourceVersion: "9", sites: [{ name: "lab" }], id: "scan-1", phase: "Running",
      total: 1, completed: 0, failed: 0, startedAt: "2026-12-08T00:00:00Z",
    }), { status: 200, headers: { "Content-Type": "application/json" } });
  };
  assert.equal((await siteNetworkApi.get()).sites[0].name, "lab");
  await siteNetworkApi.updateDiscovery("lab", {
    resourceVersion: "9",
    discovery: { enabled: true, ranges: ["10.0.0.0/24"], intervalSeconds: 30, from: { clusterID: "c", nodeName: "hub" } },
  });
  const error = await siteNetworkApi.startScan("lab", "scan-1").catch((reason) => reason);
  assert.ok(error instanceof ApiError);
  assert.equal(error.status, 502);
  assert.equal(error.message, "no hub");
  assert.deepEqual(calls.map(({ method, input }) => [method, input]), [
    ["GET", "/api/v1/station/site-network"],
    ["PUT", "/api/v1/station/site-network/sites/lab/discovery"],
    ["POST", "/api/v1/station/site-network/sites/lab/scan"],
  ]);
  assert.equal(JSON.parse(calls[2].body).id, "scan-1");
  assert.match(scan, /station-discovery-error/);
  assert.match(scan, /role="alert"/);
  assert.match(scan, /发起扫描失败：\$\{detail\}/);
});

test("administrator robot actions use existing routes and expose write receipts and failures", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  let fail = false;
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), method: init?.method ?? "GET", body: init?.body });
    if (fail) return new Response(JSON.stringify({ message: "estop held" }), { status: 409, headers: { "Content-Type": "application/json" } });
    const url = String(input);
    if (url.endsWith("/robots/power")) return new Response(JSON.stringify([{ namespace: "ns", name: "s1", status: 200, reason: "" }]), { status: 200 });
    if (url.endsWith("/robots/pose")) return new Response(JSON.stringify([{ namespace: "ns", name: "s1", status: 202, reason: "", phase: "homing", request_id: "rc-1" }]), { status: 200 });
    return new Response(null, { status: 200 });
  };
  assert.equal((await stationsApi.setRobotPower([{ namespace: "ns", name: "s1" }], "powered"))[0].status, 200);
  assert.equal((await stationsApi.robotPose([{ namespace: "ns", name: "s1" }], "home"))[0].status, 202);
  assert.equal((await stationsApi.robotPose([{ namespace: "ns", name: "s1" }], "stop"))[0].status, 202);
  assert.equal((await stationsApi.robotRollCall({ namespace: "ns", name: "s1", node_uid: "uid-1" }, "roll_call", "rc-1"))[0].phase, "homing");
  await stationsApi.setRobotPose("s1", "ns", "home");
  await stationsApi.setRobotHolder("s1", "ns", "rlark");
  await stationsApi.setRobotCall("s1", "ns", true);
  await stationsApi.requestRestart("s1", "ns", "ui-1", "7", "uid-1");
  fail = true;
  const refused = await stationsApi.setRobotPower([{ namespace: "ns", name: "s1" }], "off").catch((reason) => reason);
  assert.ok(refused instanceof ApiError);
  assert.equal(refused.status, 409);
  assert.equal(refused.message, "estop held");
  assert.deepEqual(calls.map(({ method, input }) => [method, input]), [
    ["PUT", "/api/v1/rlinf.io/v1alpha1/robots/power"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose"],
    ["PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1/robot-pose?namespace=ns"],
    ["PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1/robot-holder?namespace=ns"],
    ["PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1/robot-call?namespace=ns"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/nodes/s1/machine-restart?namespace=ns"],
    ["PUT", "/api/v1/rlinf.io/v1alpha1/robots/power"],
  ]);
  assert.deepEqual(JSON.parse(calls[0].body), { desired: "powered", robots: [{ namespace: "ns", name: "s1" }] });
  assert.equal(JSON.parse(calls[1].body).action, "home");
  assert.equal(JSON.parse(calls[2].body).action, "stop");
  assert.equal(JSON.parse(calls[3].body).action, "roll_call");
  assert.deepEqual(JSON.parse(calls[7].body), { request_id: "ui-1", node_uid: "uid-1", resource_version: "7" });
  assert.match(card, /呼叫已发出/);
  assert.match(card, /期望回位已保存/);
  assert.match(card, /alert=\{commands\.failed\}/);
  assert.match(card, /role=\{alert \? "alert" : "status"\}/);
  assert.match(holder, /已发出接管/);
  assert.match(holder, /role=\{error \? "alert" : "status"\}/);
});

test("public inventory remains metadata-only and does not watch management Nodes", () => {
  assert.match(stations, /sort: publicInventory \? "name" : undefined/);
  assert.match(stations, /limit: "200"/);
  assert.match(stations, /while \(next\)/);
  assert.match(stations, /publicInventory\s*\?\s*\{\s*metadata:\s*item\.metadata\s*\}/);
  assert.match(stations, /useRobotMachines\(!publicInventory && data\.items\.length > 0\)/);
  assert.match(stations, /publicInventory \? undefined : \{ observe: observeRobotPower, refreshAll: refreshRobotPowerNodes \}/);
  assert.match(stations, /useNodeEvents\([\s\S]*?\),\s*!publicInventory,?\s*\)/);
  assert.match(stations, /fleetByKey\.get\(key\)\?\.annotations\?\.\["rlark\.io\/power"\]/);
  assert.match(stations, /metadata\.labels \?\? robot\.labels/);
  assert.match(apiSource, /requestRestart\(node: string, namespace: string, requestID: string, resourceVersion: string, nodeUID: string\)/);
  const restartAPI = apiSource.slice(apiSource.indexOf("requestRestart(node:"), apiSource.indexOf("// Home (初始姿势)"));
  assert.match(restartAPI, /nodePath\(node\)\}\/machine-restart`, \{ namespace \}[\s\S]*?method: "POST"/);
  assert.doesNotMatch(restartAPI, /webBase|\.patch\(/);
});

test("admin scan and robot endpoints are in the method-and-path allowlist", () => {
  const allowlist = publicNginx.match(/map "\$request_method:\$uri" \$public_admin_access \{[\s\S]*?\n\}/)?.[0];
  assert.ok(allowlist);
  for (const route of [
    "GET:/rlark/api/v1/station/site-network(/spec)?",
    "GET:/rlark/api/v1/station/site-network/sites/",
    "PUT:/rlark/api/v1/station/site-network/sites/",
    "POST:/rlark/api/v1/station/site-network/sites/",
    "PUT:/rlark/api/v1/rlinf\\.io/v1alpha1/robots/power",
    "POST:/rlark/api/v1/rlinf\\.io/v1alpha1/robots/pose",
    "robot-pose|robot-call|robot-call-mute|robot-holder",
    "machine-restart",
  ]) assert.ok(allowlist.includes(route), route);
  assert.match(publicNginx, /location \/rlark\/api\/ \{[\s\S]*?auth_request \/_iam_admin_api;/);
  assert.match(publicNginx, /if \(\$public_admin_access = ""\) \{ return 404; \}/);
  assert.match(publicNginx, /map "\$public_admin_access:\$http_authorization" \$write_without_bearer \{\s+default 0;\s+"~\*\^write:Bearer .*" 0;\s+~\^write: 1;\s+\}/);
  assert.match(publicNginx, /map \$public_admin_access \$admitted_origin \{\s+default \$http_origin;\s+write "https:\/\/\$http_host";\s+\}/);
  assert.match(publicNginx, /map "\$public_admin_access:\$http_sec_fetch_site" \$write_from_other_site \{\s+default 0;\s+"~\^write:\(same-origin\)\?\$" 0;\s+~\^write: 1;\s+\}/);
  assert.match(publicNginx, /if \(\$write_without_bearer\) \{ return 401; \}/);
  assert.match(publicNginx, /if \(\$http_origin != \$admitted_origin\) \{ return 403; \}/);
  assert.match(publicNginx, /if \(\$write_from_other_site\) \{ return 403; \}/);
  assert.match(publicNginx, /proxy_pass \$\{RLARK_GATEWAY_URL\}\$rlark_upstream_uri;/);
  assert.doesNotMatch(publicNginx, /node-events/);
});

test("guest and station-operator cannot see or call administrator operations", () => {
  const allow = guest.slice(guest.indexOf("const guestCalls"), guest.indexOf("async function guestFetch"));
  assert.match(allow, /\/api\/v1\/station\/stations/);
  assert.match(allow, /cameras/);
  assert.doesNotMatch(allow, /site-network/);
  assert.doesNotMatch(allow, /robot-holder/);
  assert.doesNotMatch(allow, /robot-call/);
  assert.doesNotMatch(allow, /robot-pose/);
  assert.match(card, /\{ admin: StationAdmin; guest\?: undefined \} \| \{ guest: StationGuest; admin\?: undefined \}/);
  assert.match(card, /return admin \? <AdminStationTile [^>]*admin=\{admin\} \/> : <GuestStationTile [^>]*guest=\{guest\} \/>/);
  assert.match(adminTile, /holderSwitch: <RobotHolderSwitch/);
  assert.match(adminTile, /<div className="station-tile-action-group is-pose"/);
  assert.match(adminTile, /<RobotRollCall/);
  // What the guest's tile is made of has none of them.
  assert.doesNotMatch(guestTile, /RobotHolderSwitch|RobotRollCall|RobotPose|RobotStop|is-pose|LocateCall|useRobotCommands|vendorPageURL|Admin/);
  assert.match(guest, /<StationCard [\s\S]*?guest=\{\{/);
  assert.doesNotMatch(guest, /admin=\{/);
  assert.doesNotMatch(guest, /SiteNetworkSettingsPage|DiscoveryScan|RobotRollCall|robot-holder|site-network/);
});

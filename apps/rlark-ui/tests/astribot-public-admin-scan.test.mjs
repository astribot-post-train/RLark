import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

import { ApiError } from "../dist/test/api.js";
import { siteNetworkApi, stationsApi } from "../dist/test/astribot/api.js";
import { parseAdminRoute } from "../dist/test/utils/route.js";

const prefixNginx = await readFile(new URL("../../../astribot/release/rlark-ui.web-base.nginx.conf", import.meta.url), "utf8");
const stations = await readFile(new URL("../src/astribot/pages/Stations.tsx", import.meta.url), "utf8");
const card = await readFile(new URL("../src/astribot/pages/StationCard.tsx", import.meta.url), "utf8");
const holder = await readFile(new URL("../src/astribot/components/RobotHolderSwitch.tsx", import.meta.url), "utf8");
const guest = await readFile(new URL("../src/astribot/station-operator/main.tsx", import.meta.url), "utf8");
const scan = await readFile(new URL("../src/astribot/components/DiscoveryScan.tsx", import.meta.url), "utf8");
const settings = await readFile(new URL("../src/astribot/pages/SiteNetworkSettings.tsx", import.meta.url), "utf8");
const apiSource = await readFile(new URL("../src/astribot/api.ts", import.meta.url), "utf8");

function storage() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

function locationBlock(marker) {
  const start = prefixNginx.indexOf(marker);
  assert.notEqual(start, -1, marker);
  const end = prefixNginx.indexOf("\n    location ", start + marker.length);
  return prefixNginx.slice(start, end === -1 ? undefined : end);
}

test("a direct open and a refresh of the scan page stay on the scan route", (t) => {
  assert.deepEqual(parseAdminRoute("/admin/stations/network"), { page: "stations", sub: "network" });
  // The public document sets this meta. parseAdminRoute strips that base, so a refresh stays on the scan page.
  const meta = { content: "/rlark" };
  globalThis.document = { querySelector: () => meta };
  t.after(() => delete globalThis.document);
  assert.equal(parseAdminRoute("/rlark/admin/stations/network").page, "stations");
  assert.equal(parseAdminRoute("/rlark/admin/stations/network").sub, "network");
  assert.deepEqual(parseAdminRoute("/rlark/admin/stations/network/"), { page: "stations", sub: "network" });
  const page = locationBlock("location ~ ^/rlark/admin/stations/network/?$");
  assert.match(page, /auth_request \/_iam_page;/);
  assert.match(page, /error_page 403 = @iam_home;/);
  assert.match(page, /try_files \$station_entry =404;/);
  assert.match(settings, /role="tablist"/);
  assert.match(settings, /selectSite/);
  assert.match(settings, /设置已保存/);
  assert.match(settings, /role="alert"/);
});

test("scan select, save and start use the existing site-network routes and show failures", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), method: init?.method ?? "GET", body: init?.body });
    const url = String(input);
    if (url.endsWith("/scan") && init?.method === "POST") {
      return new Response(JSON.stringify({ message: "no hub" }), { status: 502, headers: { "Content-Type": "application/json" } });
    }
    return new Response(JSON.stringify({
      resourceVersion: "9",
      sites: [{ name: "lab" }],
      id: "scan-1",
      phase: "Running",
      total: 1,
      completed: 0,
      failed: 0,
      startedAt: "2026-12-08T00:00:00Z",
    }), { status: 200, headers: { "Content-Type": "application/json" } });
  };

  const view = await siteNetworkApi.get();
  assert.equal(view.sites[0].name, "lab");
  await siteNetworkApi.updateDiscovery("lab", {
    resourceVersion: "9",
    discovery: { enabled: true, ranges: ["10.0.0.0/24"], intervalSeconds: 30, from: { clusterID: "c", nodeName: "hub" } },
  });
  const error = await siteNetworkApi.startScan("lab", "scan-1").catch((reason) => reason);
  assert.ok(error instanceof ApiError);
  assert.equal(error.status, 502);
  assert.equal(error.message, "no hub");
  assert.deepEqual(calls.map((call) => [call.method, call.input]), [
    ["GET", "/api/v1/station/site-network"],
    ["PUT", "/api/v1/station/site-network/sites/lab/discovery"],
    ["POST", "/api/v1/station/site-network/sites/lab/scan"],
  ]);
  assert.equal(JSON.parse(calls[2].body).id, "scan-1");
  assert.match(scan, /station-discovery-error/);
  assert.match(scan, /role="alert"/);
  assert.match(scan, /发起扫描失败：\$\{detail\}/);
});

test("administrator robot actions call the existing routes and surface the server receipt", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  let fail = false;
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), method: init?.method ?? "GET", body: init?.body });
    if (fail) return new Response(JSON.stringify({ message: "estop held" }), { status: 409, headers: { "Content-Type": "application/json" } });
    const url = String(input);
    if (url.endsWith("/robots/power")) {
      return new Response(JSON.stringify([{ namespace: "ns", name: "s1", status: 200, reason: "" }]), { status: 200, headers: { "Content-Type": "application/json" } });
    }
    if (url.endsWith("/robots/pose")) {
      return new Response(JSON.stringify([{ namespace: "ns", name: "s1", status: 202, reason: "", phase: "homing", request_id: "rc-1" }]), { status: 200, headers: { "Content-Type": "application/json" } });
    }
    return new Response(null, { status: 200 });
  };

  const power = await stationsApi.setRobotPower([{ namespace: "ns", name: "s1" }], "powered");
  assert.equal(power[0].status, 200);
  const home = await stationsApi.robotPose([{ namespace: "ns", name: "s1" }], "home");
  assert.equal(home[0].status, 202);
  const stopped = await stationsApi.robotPose([{ namespace: "ns", name: "s1" }], "stop");
  assert.equal(stopped[0].status, 202);
  const roll = await stationsApi.robotRollCall({ namespace: "ns", name: "s1", node_uid: "uid-1" }, "roll_call", "rc-1");
  assert.equal(roll[0].phase, "homing");
  await stationsApi.setRobotPose("s1", "ns", "home");
  await stationsApi.setRobotHolder("s1", "ns", "rlark");
  await stationsApi.setRobotCall("s1", "ns", true);
  fail = true;
  const refused = await stationsApi.setRobotPower([{ namespace: "ns", name: "s1" }], "off").catch((reason) => reason);
  assert.ok(refused instanceof ApiError);
  assert.equal(refused.status, 409);
  assert.equal(refused.message, "estop held");

  assert.deepEqual(calls.map((call) => [call.method, call.input]), [
    ["PUT", "/api/v1/rlinf.io/v1alpha1/robots/power"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose"],
    ["PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1/robot-pose?namespace=ns"],
    ["PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1/robot-holder?namespace=ns"],
    ["PUT", "/api/v1/rlinf.io/v1alpha1/nodes/s1/robot-call?namespace=ns"],
    ["PUT", "/api/v1/rlinf.io/v1alpha1/robots/power"],
  ]);
  assert.deepEqual(JSON.parse(calls[0].body), { desired: "powered", robots: [{ namespace: "ns", name: "s1" }] });
  assert.equal(JSON.parse(calls[1].body).action, "home");
  assert.equal(JSON.parse(calls[2].body).action, "stop");
  assert.equal(JSON.parse(calls[3].body).action, "roll_call");
  assert.match(card, /呼叫已发出/);
  assert.match(card, /期望回位已保存/);
  assert.match(card, /role=\{commandFailed \? "alert" : "status"\}/);
  assert.match(holder, /已发出接管/);
  assert.match(holder, /role=\{error \? "alert" : "status"\}/);
});

test("public inventory reads labels from the station list and does not watch management Nodes", () => {
  assert.match(stations, /sort: publicInventory \? "name" : undefined/);
  assert.match(stations, /limit: "200"/);
  assert.match(stations, /while \(next\)/);
  assert.match(stations, /publicInventory \? \{ metadata: item\.metadata \}/);
  assert.match(stations, /useRobotMachines\(!publicInventory && items\.length > 0\)/);
  assert.match(stations, /publicInventory \? undefined : \{ observe: observeRobotPower \}/);
  assert.match(stations, /useNodeEvents\([\s\S]*?\), !publicInventory\)/);
  assert.match(stations, /fleetByKey\.get\(key\)\?\.annotations\?\.\["rlark\.io\/power"\]/);
  assert.match(stations, /metadata\?\.labels \?\? robot\.labels/);
  assert.doesNotMatch(apiSource, /requestRestart[\s\S]{0,400}machine-restart/);
  assert.match(apiSource, /labels: \{ \[RESTART_REQUEST_LABEL\]: requestID \}/);
});

test("the public prefix proxies only the administrator calls, each through auth_request", () => {
  const adminMap = prefixNginx.match(/map "\$iam_business_route:\$iam_upstream" \$public_admin_gateway \{[\s\S]*?\n\}/)?.[0];
  assert.ok(adminMap);
  assert.match(adminMap, /~?\^:\.\+ \$\{RLARK_GATEWAY_URL\}/);
  assert.equal(adminMap.includes("STATION_OPERATOR_URL"), false);
  assert.equal(adminMap.includes("station-operator"), false);

  const proxied = [
    ["location = /rlark/api/v1/station/site-network {", "GET HEAD"],
    ["location ~ ^/rlark/api/v1/station/site-network/sites/[^/]+/discovery$ {", "PUT"],
    ["location ~ ^/rlark/api/v1/station/site-network/sites/[^/]+/scan$ {", "GET HEAD POST"],
    ["location = /rlark/api/v1/rlinf.io/v1alpha1/robots/power {", "PUT"],
    ["location = /rlark/api/v1/rlinf.io/v1alpha1/robots/pose {", "POST"],
    ["location ~ ^/rlark/api/v1/rlinf\\.io/v1alpha1/nodes/[^/]+/robot-pose$ {", "PUT"],
    ["location ~ ^/rlark/api/v1/rlinf\\.io/v1alpha1/nodes/[^/]+/robot-holder$ {", "PUT"],
    ["location ~ ^/rlark/api/v1/rlinf\\.io/v1alpha1/nodes/[^/]+/robot-call$ {", "PUT"],
  ];
  for (const [marker, methods] of proxied) {
    const block = locationBlock(marker);
    assert.match(block, /auth_request \/_iam_api;/, marker);
    assert.match(block, /proxy_pass \$public_admin_gateway/, marker);
    assert.match(block, new RegExp(`limit_except ${methods} \\{ deny all; \\}`), marker);
    assert.equal(block.includes("$station_read_gateway"), false, marker);
    assert.equal(block.includes("STATION_OPERATOR_URL"), false, marker);
  }

  const cameras = locationBlock("location ~ ^/rlark/api/v1/rlinf\\.io/v1alpha1/nodes/[^/]+/cameras");
  assert.match(cameras, /auth_request \/_iam_api;/);
  assert.match(cameras, /proxy_pass \$station_read_gateway\$rlark_upstream;/);
  assert.equal(cameras.includes("$public_admin_gateway"), false);
  assert.equal(prefixNginx.includes("machine-restart"), false);
  assert.equal(prefixNginx.includes("node-events"), false);
  assert.equal(prefixNginx.includes("robot-call-mute"), false);
  const call = locationBlock("location ~ ^/rlark/api/v1/rlinf\\.io/v1alpha1/nodes/[^/]+/robot-call$ {");
  assert.equal(/robot-call-mute/.test(call), false);
  assert.doesNotMatch(call, /robot-call-mute/);
});

test("guest and station-operator still cannot see or call the administrator operations", () => {
  const allow = guest.slice(guest.indexOf("function isGuestAllowedRequest"), guest.indexOf("async function guestFetch"));
  assert.match(allow, /\/api\/v1\/station\/stations/);
  assert.match(allow, /cameras/);
  assert.doesNotMatch(allow, /site-network/);
  assert.doesNotMatch(allow, /robot-holder/);
  assert.doesNotMatch(allow, /robot-call/);
  assert.doesNotMatch(allow, /robot-pose/);
  assert.match(card, /const admin = surface === "admin"/);
  assert.match(card, /\{admin && <RobotHolderSwitch/);
  assert.match(card, /\{admin && <div className="station-tile-action-group is-pose"/);
  assert.match(card, /<RobotRollCall/);
  assert.match(guest, /surface="guest"/);
  assert.doesNotMatch(guest, /SiteNetworkSettingsPage|DiscoveryScan|RobotRollCall|robot-holder|site-network/);
});

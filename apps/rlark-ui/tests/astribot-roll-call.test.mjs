import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { ApiError } from "../dist/test/api.js";
import { RobotRollCall } from "../dist/test/astribot/components/RobotRollCall.js";
import { requestRollCall, rollCallBlockReason } from "../dist/test/astribot/lib/robotRollCall.js";
import { readStationCard } from "./read-station-card.mjs";

const card = await readStationCard();
const stations = (await Promise.all([
  readFile(new URL("../src/astribot/pages/Stations.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationsPage.ts", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationOverlays.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationsSelectionBar.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationListParts.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/StationsBodyParts.tsx", import.meta.url), "utf8"),
  readFile(new URL("../src/astribot/pages/useStationFleet.ts", import.meta.url), "utf8"),
])).join("\n");

const readyNote = JSON.stringify({ roll_call: { available: true, node_uid: "uid-1" } });

function storage() {
  const values = new Map();
  return {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, String(value)),
    removeItem: (key) => values.delete(key),
  };
}

function button(props) {
  return renderToStaticMarkup(React.createElement(RobotRollCall, {
    node: "s1u-047",
    namespace: "ns",
    uid: "uid-1",
    number: "47",
    powerNote: readyNote,
    zh: true,
    ...props,
  }));
}

test("a gray roll call names the guard that failed", () => {
  const open = { powerNote: readyNote, uid: "uid-1", number: "47", zh: true };
  assert.equal(rollCallBlockReason({ ...open, blocked: "驱动未就绪" }), "驱动未就绪");
  assert.equal(rollCallBlockReason({ ...open, blocked: "节点上已有未完成的重启请求" }), "节点上已有未完成的重启请求");
  assert.equal(rollCallBlockReason({ ...open, uid: "" }), "缺少节点 UID");
  assert.equal(rollCallBlockReason({ ...open, number: "" }), "缺少机器人编号");
  assert.equal(rollCallBlockReason({ ...open, powerNote: undefined }), "点名能力未上报");
  assert.equal(rollCallBlockReason({ ...open, powerNote: "{}" }), "点名能力未上报");
  assert.equal(rollCallBlockReason({ ...open, powerNote: JSON.stringify({ roll_call: null }) }), "点名能力未上报");
  assert.equal(rollCallBlockReason({ ...open, powerNote: JSON.stringify({ roll_call: { available: false } }) }), "点名能力不可用");
  assert.equal(rollCallBlockReason({ ...open, powerNote: "not-json" }), "点名能力未上报");
  assert.equal(rollCallBlockReason(open), "");
  assert.equal(rollCallBlockReason({ ...open, number: "" }).includes("未报告"), false);
  assert.equal(rollCallBlockReason({ ...open, powerNote: undefined }).includes("缺少机器人编号"), false);
});

test("the roll call button stays disabled and shows that reason", () => {
  const missingNumber = button({ number: "" });
  assert.match(missingNumber, /disabled=""/);
  assert.match(missingNumber, /title="缺少机器人编号"/);
  assert.match(missingNumber, /<small class="station-tile-action-note" role="status">缺少机器人编号<\/small>/);
  assert.doesNotMatch(missingNumber, /机器人未报告点名能力/);

  const missingUID = button({ uid: "" });
  assert.match(missingUID, /title="缺少节点 UID"/);
  assert.match(missingUID, />缺少节点 UID</);

  const unreported = button({ powerNote: undefined });
  assert.match(unreported, /title="点名能力未上报"/);
  assert.match(unreported, />点名能力未上报</);

  const unavailable = button({ powerNote: JSON.stringify({ roll_call: { available: false, node_uid: "uid-1" } }) });
  assert.match(unavailable, /title="点名能力不可用"/);
  assert.match(unavailable, />点名能力不可用</);

  const driver = button({ blocked: "驱动未就绪" });
  assert.match(driver, /disabled=""/);
  assert.match(driver, /title="驱动未就绪"/);
  assert.match(driver, />驱动未就绪</);

  const enabled = button({});
  assert.doesNotMatch(enabled, /disabled/);
  assert.match(enabled, />点名</);
  assert.doesNotMatch(enabled, /station-tile-action-note/);

  assert.match(card, /<RobotRollCall/);
  assert.match(card, /uid=\{station\.spec\.nodeUID\}/);
  assert.match(card, /number=\{labels\?\.\["rlark\.io\/robot-id"\]\}/);
  assert.match(card, /tile\.power !== "ready" \? t\("驱动未就绪"/);
  assert.match(stations, /nodesByKey\[key\]\?\.metadata\.annotations\?\.\["rlark\.io\/power"\]\s*\?\?\s*fleetByKey\.get\(key\)\?\.annotations\?\.\["rlark\.io\/power"\]/);
});

test("a ready roll call posts start and stop, and an authorization denial is not success", async () => {
  globalThis.sessionStorage = storage();
  globalThis.window = { dispatchEvent() {} };
  const calls = [];
  let status = 200;
  let payload = [{ namespace: "ns", name: "s1u-047", status: 200, reason: "", phase: "homing", request_id: "rc-1" }];
  globalThis.fetch = async (input, init) => {
    calls.push({ input: String(input), method: init?.method ?? "GET", body: init?.body });
    if (status === 401) return new Response("", { status: 401, statusText: "" });
    return new Response(JSON.stringify(payload), { status, headers: { "Content-Type": "application/json" } });
  };

  const robot = { name: "s1u-047", namespace: "ns", node_uid: "uid-1" };
  const started = await requestRollCall(robot, false, "rc-1", true);
  assert.equal(started.kind, "accepted");
  assert.equal(started.reply.phase, "homing");

  payload = [{ namespace: "ns", name: "s1u-047", status: 200, reason: "", phase: "stopping", request_id: "rc-1" }];
  const stopped = await requestRollCall(robot, true, "rc-1", true);
  assert.equal(stopped.kind, "accepted");
  assert.equal(stopped.reply.phase, "stopping");

  status = 403;
  payload = { message: "需要管理员" };
  const denied = await requestRollCall(robot, false, "rc-2", true);
  assert.equal(denied.kind, "denied");
  assert.equal(denied.status, 403);
  assert.equal(denied.text, "需要管理员");

  status = 200;
  payload = [{ namespace: "ns", name: "s1u-047", status: 403, reason: "", phase: "homing" }];
  const deniedRobot = await requestRollCall(robot, false, "rc-3", true);
  assert.equal(deniedRobot.kind, "denied");
  assert.equal(deniedRobot.text, "授权拒绝");
  assert.notEqual(deniedRobot.kind, "accepted");

  status = 401;
  payload = { message: "" };
  const unauthorized = await requestRollCall(robot, true, "rc-1", true);
  assert.equal(unauthorized.kind, "denied");
  assert.equal(unauthorized.text, "授权拒绝");
  assert.ok(unauthorized.text);
  assert.equal(unauthorized instanceof ApiError, false);

  assert.deepEqual(calls.map((call) => [call.method, call.input, JSON.parse(call.body).action]), [
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose", "roll_call"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose", "roll_call_stop"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose", "roll_call"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose", "roll_call"],
    ["POST", "/api/v1/rlinf.io/v1alpha1/robots/pose", "roll_call_stop"],
  ]);
  assert.deepEqual(JSON.parse(calls[0].body).robots, [{ name: "s1u-047", namespace: "ns", node_uid: "uid-1" }]);
});

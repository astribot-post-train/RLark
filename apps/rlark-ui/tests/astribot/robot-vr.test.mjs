import assert from "node:assert/strict";
import test from "node:test";
import { headsetState, parseRobotVR } from "../../dist/test/astribot/lib/robotVR.js";

const headset = (usb, browser = null) => ({ serial: "3487C10J6Q08WG", name: "Quest 3S", usb, browser, devtools: browser });

test("a robot's VR annotation is read only when it holds headsets; anything else shows nothing", () => {
  assert.equal(parseRobotVR(undefined), null);
  assert.equal(parseRobotVR("not json"), null);
  assert.equal(parseRobotVR("{}"), null);
  assert.deepEqual(parseRobotVR('{"state":"none","headsets":[],"keys":[]}')?.headsets, []);
});

test("a headset is ready only when authorized with its browser; otherwise it says what keeps it from use", () => {
  assert.deepEqual(headsetState(headset("device", true), true), { text: "可用", tone: "ready" });
  assert.deepEqual(headsetState(headset("device", false), false), { text: "No browser", tone: "warn" });
  assert.deepEqual(headsetState(headset("unauthorized"), true), { text: "USB 未授权", tone: "warn" });
  assert.deepEqual(headsetState(headset("recovery"), false), { text: "recovery", tone: "warn" });
});

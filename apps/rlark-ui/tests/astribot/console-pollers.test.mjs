import assert from "node:assert/strict";
import test from "node:test";
import { ApiError } from "../../dist/test/api.js";
import * as cameraRequests from "../../dist/test/astribot/lib/cameraRequests.js";
import * as cameras from "../../dist/test/astribot/lib/cameras.js";
import * as robotPowerNote from "../../dist/test/astribot/lib/robotPowerNote.js";
import { fakeWindow, loadModule, mountHook, pollingOn, settled } from "../react-hooks.mjs";

const bilingual = (zh) => (chinese, english) => (zh ? chinese : english);

// Runs the timers set so far.
const tickOf = (browser) => async () => {
  for (const [id, step] of [...browser.timers]) { browser.timers.delete(id); step(); }
  await settled();
};

test("the node page polls its cameras only while they are shown, keeps the last frames, and lets them go with the node", async () => {
  const browser = fakeWindow();
  const props = { foreground: true, active: true, node: "s1u-01" };
  const ok = { state: "ok", fps: 30, age_seconds: 0 };
  let answer = async () => ({ state: "ok", cameras: { head: ok, torso: { ...ok, state: "absent" } }, updated_at: 0 });
  let frame = 0;
  let missing = false;
  let reports = 0;
  const revoked = [];
  const globals = {
    window: browser.window, document: { hidden: false }, performance, AbortSignal, URL: { revokeObjectURL: (url) => revoked.push(url) },
  };
  const mounted = mountHook("components/useNodeCameras.ts", {
    "../../api.js": { requestJson: () => (reports++, answer()) },
    "../lib/cameraPreview": { fetchCameraSnapshot: async () => {
      if (missing) throw new Error("no frame yet");
      return { url: `frame-${++frame}` };
    } },
    "../lib/cameras": cameras,
    "../lib/cameraRequests": cameraRequests,
    "../lib/pollSerially": pollingOn(browser),
    "./useCameraSnapshots": loadModule("components/useCameraSnapshots.ts", { "../lib/pollSerially": pollingOn(browser) }, globals),
    "./usePageForeground": { usePageForeground: () => props.foreground },
  }, (module) => module.useNodeCameras(true, props.node, "site", props.active), globals);
  const tick = tickOf(browser);

  await settled();
  await tick();
  assert.equal(mounted.current.frames.head.url, "frame-1");
  assert.equal(mounted.current.frames.torso, undefined);
  await tick();
  assert.equal(mounted.current.frames.head.url, "frame-2");
  assert.deepEqual(revoked, ["frame-1"]);
  missing = true;
  await tick();
  assert.equal(mounted.current.missed.head, "no frame yet");
  assert.equal(mounted.current.frames.head.url, "frame-2");

  for (const hidden of [{ foreground: false }, { active: false }]) {
    Object.assign(props, hidden);
    mounted.render();
    assert.equal(browser.timers.size, 0);
    assert.equal(mounted.current.frames.head.url, "frame-2");
    const before = reports;
    Object.assign(props, { foreground: true, active: true });
    mounted.render();
    await settled();
    assert.equal(reports, before + 1);
  }

  answer = async () => { throw new Error("unreachable"); };
  await tick();
  assert.deepEqual([mounted.current.report, mounted.current.failure], [undefined, "unreachable"]);
  props.node = "s1u-02";
  mounted.render();
  await settled();
  assert.deepEqual(revoked, ["frame-1", "frame-2"]);
  assert.deepEqual(Object.keys(mounted.current.frames), []);
});

test("a scan start whose answer was lost is asked again under its ID until a read shows the scan", async () => {
  const sent = [];
  let refresh;
  let latest = null;
  let made = 0;
  const mounted = mountHook("components/DiscoveryScan.tsx", {
    "../../api": { ApiError },
    "../../hooks": { useAutoRefresh: (read) => { refresh = read; } },
    "../siteNetworkApi": { siteNetworkApi: {
      getScan: async () => latest,
      startScan: async (_site, id) => { sent.push(id); throw new Error("lost"); },
    } },
    "../i18n": { bilingual },
    "../lib/randomUUID": { randomUUID: () => `scan-${++made}` },
  }, (module) => module.useDiscoveryScan("lab", false));
  const press = async () => { await mounted.current.start(); await settled(); };
  await press();
  await press();
  assert.deepEqual(sent, ["scan-1", "scan-1"]);
  assert.deepEqual([mounted.current.error, mounted.current.starting], ["Could not start the scan: lost", false]);
  latest = { id: "scan-1", phase: "Failed" };
  await refresh();
  await settled();
  assert.equal(mounted.current.error, "");
  await press();
  assert.deepEqual(sent, ["scan-1", "scan-1", "scan-2"]);
});

// The roll call button's text, note and press, over a Gateway that gives the answers in turn.
function mountRollCall(answers) {
  const browser = fakeWindow();
  const asked = [];
  const stationsApi = {
    robotRollCall: async (_robot, action, id) => {
      asked.push([action, id]);
      const answer = answers.shift();
      if (answer instanceof Error) throw answer;
      return [{ status: 200, reason: "", ...answer }];
    },
  };
  const props = { note: { available: true, node_uid: "uid-1" } };
  let made = 0;
  const globals = { AbortSignal };
  const modules = { "../api.js": { stationsApi }, "../i18n.js": { bilingual }, "../lib/robotPowerNote.js": robotPowerNote };
  const mounted = mountHook("components/RobotRollCall.tsx", {
    ...modules,
    "../lib/pollSerially.js": pollingOn(browser),
    "../lib/randomUUID.js": { randomUUID: () => `call-${++made}` },
    "../lib/robotRollCall.js": loadModule("lib/robotRollCall.ts", {
      "../../api.js": { ApiError }, "../api.js": { stationsApi }, "../i18n.js": { bilingual }, "./robotPowerNote.js": robotPowerNote,
      "./robotReasons.js": { robotReasonLabel: (reason) => reason },
    }, globals),
  }, (module) => module.RobotRollCall({
    node: "s1u-01", namespace: "site", uid: "uid-1", number: "1", zh: false, powerNote: JSON.stringify({ roll_call: props.note }),
  }), globals);
  const shown = () => {
    const [button, note] = mounted.current.props.children;
    return [button.props.children, button.props.disabled, note && note.props.children, note && note.props.role];
  };
  const press = () => mounted.current.props.children[0].props.onClick();
  return { asked, press, shown, tick: tickOf(browser), report: (note) => { Object.assign(props.note, note); mounted.render(); } };
}

test("a roll call is sent once a press, followed by its receipts, and ended under the same ID", async () => {
  const { asked, press, shown, tick } = mountRollCall([
    { phase: "homing" }, { phase: "answering" }, new Error("lost"), { phase: "stopping" }, { phase: "closed" },
  ]);
  assert.deepEqual(shown().slice(0, 2), ["Roll call", false]);
  press();
  press();
  await Promise.resolve();
  assert.deepEqual(shown(), ["End roll call", true, "Starting roll call", "status"]);
  await settled();
  assert.deepEqual(asked, [["roll_call", "call-1"]]);
  assert.deepEqual(shown(), ["End roll call", false, "Returning home", "status"]);
  await tick();
  assert.deepEqual(shown(), ["End roll call", false, "Answering roll call", "status"]);
  press();
  await settled();
  assert.deepEqual(shown(), ["End roll call", false, "Closure unconfirmed", "alert"]);
  await tick();
  assert.deepEqual(shown(), ["End roll call", false, "Closing roll call", "status"]);
  await tick();
  assert.deepEqual(shown(), ["Roll call", false, "Roll call closed", "status"]);
  assert.deepEqual(asked.slice(2), [["roll_call_stop", "call-1"], ["roll_call_status", "call-1"], ["roll_call_status", "call-1"]]);
  await tick();
  assert.equal(asked.length, 5);
});

test("a refused roll call is not followed, and a refused end leaves the one that runs", async () => {
  const { asked, press, report, shown, tick } = mountRollCall([
    { status: 403, reason: "not allowed" }, { status: 502, reason: "not reached" }, { status: 403, reason: "not allowed" },
  ]);
  press();
  await settled();
  assert.deepEqual(shown(), ["Roll call", false, "Roll call failed · not allowed", "alert"]);
  press();
  await settled();
  assert.deepEqual(shown(), ["Roll call", false, "not reached", "status"]);
  report({ phase: "nodding", request_id: "elsewhere" });
  assert.deepEqual(shown(), ["End roll call", false, "Nodding", "status"]);
  press();
  await settled();
  assert.deepEqual(asked.at(-1), ["roll_call_stop", "elsewhere"]);
  assert.equal(shown()[0], "End roll call");
  assert.equal(shown()[2], "Nodding");
  await tick();
  assert.equal(asked.length, 3);
});

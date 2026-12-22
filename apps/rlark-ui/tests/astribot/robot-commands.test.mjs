import assert from "node:assert/strict";
import test from "node:test";
import * as i18n from "../../dist/test/astribot/i18n.js";
import * as robotPose from "../../dist/test/astribot/lib/robotPose.js";
import * as robotRepair from "../../dist/test/astribot/lib/robotRepair.js";
import { mountHook } from "../react-hooks.mjs";

const station = { metadata: { name: "s1", namespace: "ns" } };

function mount(annotations, write) {
  const calls = [];
  const setRobotCall = async (...args) => { calls.push(args); await write?.(); };
  const hook = mountHook("components/useRobotCommands.ts", {
    "../api": { stationsApi: { setRobotCall } }, "../i18n": i18n,
    "../lib/robotPose": robotPose, "../lib/robotRepair": robotRepair,
  }, ({ useRobotCommands }) => useRobotCommands(station, {}, annotations, false));
  return { hook, calls };
}

test("ending the call of a failed repair writes it on, then off", async () => {
  const { hook, calls } = mount({ "rlark.io/repair": JSON.stringify({ phase: "called", steps: [] }) });
  assert.equal(hook.current.calling, true);
  await hook.current.toggleCall();
  hook.render();
  assert.deepEqual(calls, [["s1", "ns", true], ["s1", "ns", false]]);
  assert.equal(hook.current.calling, false);
  assert.equal(hook.current.receipt, "Locate call stopped");
});

test("a refused call shows its reason and leaves the button as the Node has it", async () => {
  const { hook } = mount({}, () => Promise.reject(new Error("refused")));
  await hook.current.toggleCall();
  hook.render();
  assert.deepEqual([hook.current.calling, hook.current.failed, hook.current.receipt], [false, true, "refused"]);
});

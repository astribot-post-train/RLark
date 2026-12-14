import assert from "node:assert/strict";
import test from "node:test";
import { clusterMenuActions } from "../../dist/test/astribot/lib/clusterActions.js";

test("cluster actions follow the lifecycle and block repeat submissions", () => {
  for (const [phase, runningJobs, enabled] of [
    ["Online", 1, ["cordon"]],
    ["Draining", 1, ["cordon", "undrain"]],
    ["Cordoned", 1, ["uncordon", "drain"]],
    ["Cordoned", 0, ["uncordon", "delist", "delete"]],
    ["Delisted", 0, ["restore", "delete"]],
  ]) {
    const cluster = { phase, runningJobs };
    const actions = clusterMenuActions(cluster, false, true);
    assert.deepEqual(actions.filter(item => !item.disabled).map(item => item.action), enabled);
    assert.ok(clusterMenuActions(cluster, true, false).every(item => item.disabled));
    if (phase === "Delisted") {
      assert.deepEqual(actions.map(item => item.action), enabled);
      assert.equal(actions.find(item => item.action === "delete").danger, true);
    }
  }
});

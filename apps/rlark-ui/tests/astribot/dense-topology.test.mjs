import assert from "node:assert/strict";
import test from "node:test";
import { shouldUseDenseGlobalTopology } from "../../dist/test/astribot/pages/network-observability/denseTopology.js";

test("dense global topology switches only above the node or path threshold", () => {
  assert.equal(shouldUseDenseGlobalTopology(14, 80), false);
  assert.equal(shouldUseDenseGlobalTopology(24, 80), false);
  assert.equal(shouldUseDenseGlobalTopology(25, 0), true);
  assert.equal(shouldUseDenseGlobalTopology(14, 81), true);
});

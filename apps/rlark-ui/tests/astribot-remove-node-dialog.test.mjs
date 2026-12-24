import assert from "node:assert/strict";
import test from "node:test";
import * as i18n from "../dist/test/astribot/i18n.js";
import * as nodeNetwork from "../dist/test/astribot/lib/nodeNetwork.js";
import { copy } from "../dist/test/i18n.js";
import { findAll, jsxRuntime, loadPage, withParts } from "./astribot/hooks.mjs";

const { RemovalImpact } = loadPage("RemoveNodeImpact.tsx", {
  "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "../lib/nodeNetwork": nodeNetwork, "../../i18n": { copy },
  "../components/useNodeBrowserFilters": { phaseOf: () => "Running" },
  "../../utils/nodes": { getNodeCategories: () => ["cloud"], categoryLabels: { cloud: { zh: "", en: "" } } },
});

// The workloads the dialog names, and what it says of the others.
function workloads(pods) {
  const tree = withParts(RemovalImpact({
    node: { metadata: { name: "worker-1" } }, target: { cluster: { name: "lab" }, nodeUID: "uid-1", pods }, zh: false,
  }));
  const textsOf = (className) => findAll(tree, ({ props }) => props.className === className).map(({ props }) => props.children);
  return {
    visible: textsOf("tag-value-chip"),
    hidden: textsOf("remove-node-workload-more"),
    empty: textsOf("remove-node-empty-workloads").length,
  };
}

test("workload preview reports an empty list without hidden items", () => {
  assert.deepEqual(workloads([]), { visible: [], hidden: [], empty: 1 });
});

test("workload preview keeps all items when the list fits", () => {
  assert.deepEqual(workloads(["task-a", "task-b"]), { visible: ["task-a", "task-b"], hidden: [], empty: 0 });
  assert.deepEqual(workloads(["a", "b", "c", "d", "e", "f"]).hidden, []);
});

test("workload preview limits long lists and reports the hidden count", () => {
  assert.deepEqual(workloads(["a", "b", "c", "d", "e", "f", "g", "h"]), {
    visible: ["a", "b", "c", "d", "e", "f"], hidden: ["2 more"], empty: 0,
  });
});

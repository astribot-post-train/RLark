import assert from "node:assert/strict";
import test from "node:test";
import { buildNodeWorkloads, nodeWorkloadKey } from "../../dist/test/utils/nodeWorkloads.js";
import * as displayName from "../../dist/test/astribot/lib/displayName.js";
import * as nodeNetwork from "../../dist/test/astribot/lib/nodeNetwork.js";
import * as stationDisplay from "../../dist/test/astribot/lib/stationDisplay.js";
import * as stationKeys from "../../dist/test/astribot/lib/stationKeys.js";
import * as nodeRemoval from "../../dist/test/astribot/lib/nodeRemoval.js";
import { findAll, withParts } from "./hooks.mjs";
import { loadModule, mountHook } from "../react-hooks.mjs";

const bilingual = (zh) => (chinese, english) => (zh ? chinese : english);
// Two clusters may both have a node of one name: only the first one's runs the job.
const nodes = ["busy", "idle"].map((namespace) => ({ metadata: { name: "node-1", namespace }, spec: {}, status: { phase: "Online" } }));
const nodeWorkloads = buildNodeWorkloads(
  [{ metadata: { name: "train-task", labels: { "rlinf.io/job": "train" } } }],
  [{ metadata: { namespace: "busy", name: "pod" }, spec: { taskName: "train-task" }, status: { phase: "Running", node: "node-1" } }],
);
const shared = {
  "../../utils/nodeWorkloads": { nodeWorkloadKey },
  "../../utils/nodes": {
    categoryLabels: { cloud: {}, edge: {}, robot: {}, dev: {}, unknown: {} },
    getNodeCategories: () => ["cloud"], getNodeLocation: () => "", hasNodeCategory: () => true,
    getNodeResourceSummary: () => ({ lines: [] }),
  },
  "../../utils/nodeVisibility": { getNodeAllLabels: () => ({}) },
  "../i18n": { bilingual },
  "../lib/displayName": displayName,
  "../lib/nodeNetwork": nodeNetwork,
  "../lib/nodeRole": { isControlPlaneLabels: () => false },
  "../lib/stationDisplay": stationDisplay,
  "../lib/stationKeys": stationKeys,
};

test("the node table names the jobs of each node in its own cluster", () => {
  const modules = {
    ...shared,
    "../lib/machineLAN": { machineLANKey: () => "" },
    "../lib/nodeRemoval": nodeRemoval,
    "../lib/robotHolder": { vendorHolds: () => false },
    "./removalProgressContext": { useRemovalProgress: () => ({ entryFor: () => undefined }) },
    "./useNodeBrowserFilters": {
      namespaceOf: (node) => node.metadata.namespace, phaseOf: (node) => node.status.phase,
    },
  };
  const browser = { pagedNodes: nodes, filteredNodes: nodes, filters: [], tabs: [], clusterOf: () => undefined, locationOf: () => "" };
  const row = loadModule("components/NodeResourceRow.tsx", modules);
  const mounted = mountHook("components/NodeResourceBrowser.tsx", (react) => ({
    ...shared, react,
    "../../api": { hasAuthSession: () => false },
    "../../components/shared": { useColumnFilter: () => ({ openFor: () => undefined }) },
    "./NodeResourceTable": loadModule("components/NodeResourceTable.tsx", { ...shared, react, "./NodeResourceRow": row }),
    "./useNodeBrowserFilters": { useNodeBrowserFilters: () => browser },
    "./useNodeNetworks": { useNodeNetworks: () => ({}) },
    "./useRemovalSync": { useRemovalSync: () => ({ activeRemovals: [] }) },
    "./useRobotMachines": { useRobotMachines: () => ({ machines: {}, lan: {} }) },
  }), (module) => withParts(module.NodeResourceBrowser({ nodes, clusters: [], nodeWorkloads, copy: { nav: {} } })));
  const cells = findAll(mounted.current, (element) => element.props.className === "node-row-task");
  assert.deepEqual(cells.map((cell) => [cell.props.title, cell.props.children[1]]), [["train", "1 jobs · 1 workers"], ["", "None"]]);
});

test("searching a job's name finds the node that runs it", () => {
  const mounted = mountHook("components/useNodeBrowserFilters.ts", shared, (module) => module.useNodeBrowserFilters({
    nodes, clusters: [], nodeWorkloads, nodeNetworks: {}, c: { status: {} }, zh: false, initialCategory: "all", initialQuery: "train",
  }));
  assert.deepEqual(mounted.current.filteredNodes.map((node) => node.metadata.namespace), ["busy"]);
});

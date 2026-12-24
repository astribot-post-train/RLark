import assert from "node:assert/strict";
import test from "node:test";
import * as i18n from "../../dist/test/astribot/i18n.js";
import * as machine from "../../dist/test/astribot/lib/machine.js";
import * as machineJoin from "../../dist/test/astribot/lib/machineJoin.js";
import * as machineSelection from "../../dist/test/astribot/lib/machineSelection.js";
import * as nodeJoin from "../../dist/test/astribot/lib/nodeJoin.js";
import { loadPage } from "./hooks.mjs";

const { joinOperations } = loadPage("joinOperations.ts", {
  "../i18n": i18n, "../lib/machine.js": machine, "../lib/machineJoin": machineJoin,
  "../lib/machineSelection": machineSelection, "../lib/nodeJoin": nodeJoin,
});

// station-controller names the machine's operation after the NodeJoin that joins it.
const scanned = {
  name: "gpu-1", node_name: "gpu-1", phase: "Admitted", joining: true, admit_cluster_id: "c1", operation: "c1.gpu-1",
  requested_at: new Date().toISOString(), join: { phase: "Running", stage: "install" },
};
const robot = { ...scanned, name: "s1u", node_name: "s1u", operation: "join-s1u", join: { phase: "Running", stage: "Push" } };
const join = (name) => ({
  metadata: { name: `c1.${name}` },
  spec: { nodeName: name, machine: { address: "10.0.0.7", user: "root" } },
  status: { phase: "Running", stage: "install" },
});

test("a scanned server joining over SSH is one operation, its NodeJoin's", () => {
  const records = { machines: [scanned, robot], sshJoins: [join("gpu-1")], admissions: [] };
  const keys = Array.from(joinOperations(records, "c1", false), ({ key }) => key);
  assert.deepEqual(keys, ["batch:s1u", "ssh:c1.gpu-1"]);
});

test("the machine list leaves out the SSH join a scanned machine shows as under way", () => {
  const joins = [join("gpu-1"), join("typed")];
  const records = (listed) => machineSelection.manualJoinRows(joins, listed, false).map(({ record }) => record);
  assert.deepEqual(records([scanned, robot]), ["c1.typed"]);
  assert.deepEqual(records([]), ["c1.gpu-1", "c1.typed"]);
});

test("a scanned server's stopped SSH join keeps its row, with its stage and record", () => {
  const stopped = {
    ...scanned, joining: false, admissible: false, problem: "JoinBlocked", join: { phase: "Failed", stage: "install" },
  };
  const failed = { ...join("gpu-1"), status: { phase: "Failed", stage: "install" } };
  const [row] = machineSelection.manualJoinRows([failed], [stopped], false);
  assert.deepEqual([row.record, row.phase, row.stage], ["c1.gpu-1", "Failed", nodeJoin.joinStageLabel("install", "en")]);
});

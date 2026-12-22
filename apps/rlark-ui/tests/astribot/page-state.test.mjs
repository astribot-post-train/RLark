import assert from "node:assert/strict";
import test from "node:test";
import { ApiError } from "../../dist/test/api.js";
import * as i18n from "../../dist/test/astribot/i18n.js";
import * as machine from "../../dist/test/astribot/lib/machine.js";
import * as robotPower from "../../dist/test/astribot/lib/robotPower.js";
import * as siteNetwork from "../../dist/test/astribot/lib/siteNetwork.js";
import * as storageClass from "../../dist/test/astribot/lib/storageClass.js";
import { copy } from "../../dist/test/i18n.js";
import { findAll, hookRuntime, jsxRuntime, loadPage, settle } from "./hooks.mjs";

const refused = (message) => Promise.reject(new Error(message));
const plain = (value) => JSON.parse(JSON.stringify(value));
const alerts = (tree) => findAll(tree, ({ props }) => props.role === "alert").map(({ props }) => props.children);

// useAction as the pages use it, kept in the page's own state.
const useActionOf = (react) => () => {
  const [error, setError] = react.useState("");
  return { pending: false, error, setError, run: (work) => work().catch((reason) => setError(reason.message)) };
};

test("a record opened from the lists stays collapsed through the polls", async () => {
  const { react, render } = hookRuntime();
  let poll;
  const joins = ["a", "b"].map((name) => ({ metadata: { name }, spec: { machine: {} } }));
  const { SSHJoin } = loadPage("SSHJoin.tsx", {
    react, "react/jsx-runtime": jsxRuntime,
    "../api": { nodeJoinsApi: { list: async () => [...joins] } },
    "../components/useAction": { useAction: useActionOf(react) },
    "../../hooks": { useAutoRefresh: (fetcher) => { poll = fetcher; } },
    "../lib/clusterProvision": { tunnelEndpointProblem: () => "" },
    "../lib/nodeJoin": { joinStageLabel: () => "", nodeJoinView: () => ({ stages: [] }) },
  });
  let selectedOperation = { record: "a" };
  const rows = () => findAll(render(() => SSHJoin({ zh: false, clusterID: "c", selectedOperation })),
    ({ props }) => props.className?.startsWith("cert-list-row"));
  const expanded = () => rows().map(({ props }) => props.className.endsWith("expanded"));
  rows();
  await poll();
  assert.deepEqual(expanded(), [true, false]);
  rows()[1].props.onClick();
  await poll();
  assert.deepEqual(expanded(), [false, true]);
  selectedOperation = { record: "a" };
  assert.deepEqual(expanded(), [true, false], "opening the same record again shows it");
});

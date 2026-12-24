import assert from "node:assert/strict";
import test from "node:test";
import * as i18n from "../../dist/test/astribot/i18n.js";
import * as nodeOperation from "../../dist/test/astribot/lib/nodeOperation.js";
import { findAll, hookRuntime, jsxRuntime, loadPage, settle, withParts } from "./hooks.mjs";

const running = { metadata: { name: "op", namespace: "ns" }, spec: { action: "Join", nodeName: "n1" }, status: { phase: "Running" } };

// The panel with the drawer of its one operation open. escapes holds what an Escape press calls.
async function openDrawer(poll) {
  const { react, render } = hookRuntime();
  const escapes = [];
  const dialogKeyboard = { useEscape: (onClose, pending) => escapes.push({ onClose, pending }) };
  const { NodeOperations } = loadPage("NodeOperations.tsx", {
    react, "react/jsx-runtime": jsxRuntime, "../i18n": i18n,
    "../components/Drawer": loadPage("../components/Drawer.tsx", {
      "react/jsx-runtime": jsxRuntime, "../i18n": i18n, "./dialogKeyboard": dialogKeyboard,
    }),
    "../components/useAbortableRead": loadPage("../components/useAbortableRead.ts", { react }),
    "../lib/nodeOperation": nodeOperation,
    "../lib/nodeOperationReads": { readNodeOperations: async () => [running], pollNodeOperation: poll },
  });
  const panel = () => render(() => NodeOperations({ clusterID: "c1", zh: false, nodeAt: () => ({ metadata: { name: "n1" } }) }));
  const drawer = () => findAll(panel(), ({ type }) => type.name === "NodeOperationDrawer")[0];
  panel();
  await settle();
  findAll(panel(), ({ type }) => type.name === "OperationRow")[0].props.onOpen();
  return { drawer, escapes };
}

test("Escape closes the operation drawer", async () => {
  const { drawer, escapes } = await openDrawer(async () => running);
  withParts(drawer());
  assert.equal(escapes.at(-1)?.pending, false);
  escapes.at(-1).onClose();
  assert.equal(drawer(), undefined);
});

test("an open drawer follows its operation until it ends, however long it runs", async () => {
  const reads = [];
  const poll = (name, clusterID, { maxAttempts, onUpdate }) => {
    for (let attempt = 1; attempt <= Math.min(maxAttempts, 200); attempt++) {
      reads.push(attempt);
      onUpdate({ ...running, status: { phase: attempt === 200 ? "Succeeded" : "Running" } });
    }
  };
  const { drawer } = await openDrawer(async (...args) => poll(...args));
  drawer();
  assert.equal(drawer().props.operation.status.phase, "Succeeded");
  assert.equal(reads.length, 200);
});

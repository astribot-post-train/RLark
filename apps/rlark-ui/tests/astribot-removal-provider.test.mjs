import assert from "node:assert/strict";
import test from "node:test";
import * as nodeOperation from "../dist/test/astribot/lib/nodeOperation.js";
import * as nodeRemoval from "../dist/test/astribot/lib/nodeRemoval.js";
import * as readAllPages from "../dist/test/astribot/lib/readAllPages.js";
import { randomUUID } from "../dist/test/astribot/lib/randomUUID.js";
import * as stationKeys from "../dist/test/astribot/lib/stationKeys.js";
import { fakeWindow, loadModule, mountHook, pollingOn, settled } from "./react-hooks.mjs";

const removal = (name, phase, { ageHours = 1, nodeName = "worker-1" } = {}) => ({
  metadata: { name, creationTimestamp: new Date(Date.now() - ageHours * 3600_000).toISOString() },
  spec: { action: "Remove", nodeName, nodeUID: "uid-1" },
  status: { phase, conditions: [] },
});

// The provider with a Gateway whose list pages and answers to a removal the test gives.
async function mountProvider({ pages, removeNode }) {
  const browser = fakeWindow();
  const requestIDs = [];
  const api = {
    stationsApi: {
      listNodeOperations: async (_cluster, _signal, token) => pages()[token ?? 0],
      removeNode: (_cluster, _node, requestID) => (requestIDs.push(requestID), removeNode()),
    },
  };
  const globals = { window: browser.window, sessionStorage: browser.sessionStorage, document: { hidden: false } };
  const shared = {
    "../api": api,
    "../lib/nodeRemoval": nodeRemoval,
    "../lib/nodeOperation": nodeOperation,
    "../lib/nodeOperationReads": loadModule("lib/nodeOperationReads.ts", { "../api.js": api, "./readAllPages.js": readAllPages }),
    "../lib/pollSerially": pollingOn(browser),
    "../lib/randomUUID": { randomUUID },
    "../lib/stationKeys": stationKeys,
    "../i18n": { bilingual: (zh) => (chinese, english) => (zh ? chinese : english) },
    "./removalProgressContext": { RemovalProgressContext: { Provider: "Provider" } },
  };
  shared["./removalEntries"] = loadModule("components/removalEntries.ts", shared, globals);
  const mounted = mountHook("components/RemovalProgress.tsx", (react) => ({
    ...shared, "./useRemovalStore": loadModule("components/useRemovalStore.ts", { react, ...shared }, globals),
  }), (module) => module.RemovalProgressProvider({ zh: false, children: null }), globals);
  const progress = () => mounted.current.props.value;
  progress().registerClusters(["cluster"]);
  await settled();
  const toast = () => mounted.current.props.children[2]?.props?.toast;
  // The drawer of the node's removal; it is the last of what the provider draws.
  const drawer = async () => {
    progress().openDrawer("cluster", "worker-1");
    await settled();
    return mounted.current.props.children[3].props;
  };
  return { browser, drawer, progress, requestIDs, toast, entry: () => progress().entryFor("cluster", "worker-1") };
}

const refuse = async () => { throw new Error("Station API request failed"); };
const input = { clusterID: "cluster", nodeName: "worker-1", nodeUID: "uid-1" };

test("a refused removal leaves no removal behind and tells its caller", async () => {
  const { progress, entry } = await mountProvider({ pages: () => [{ items: [] }], removeNode: refuse });
  await assert.rejects(progress().start(input), /Station API request failed/);
  await settled();
  assert.equal(entry(), undefined);
});

test("a refused retry keeps the failed removal and shows why", async () => {
  const { progress, entry, toast } = await mountProvider({
    pages: () => [{ items: [removal("old", "Failed")] }], removeNode: refuse,
  });
  await progress().retry("cluster", "worker-1");
  await settled();
  assert.equal(entry().operation.metadata.name, "old");
  assert.match(toast().message, /not submitted: Station API request failed/);
});

test("a retry is followed although the list still answers with the failed removal first", async () => {
  let items = [removal("old", "Failed")];
  let answer;
  const { progress, entry } = await mountProvider({
    pages: () => [{ items }], removeNode: () => new Promise((resolve) => { answer = resolve; }),
  });
  const retried = progress().retry("cluster", "worker-1");
  // A new node reads the list again while the request is out.
  progress().registerNodes("cluster", [{ name: "worker-9" }]);
  await settled();
  assert.equal(entry().operation, undefined);
  answer(removal("new", "Running", { ageHours: 0 }));
  items = [...items, removal("new", "Blocked", { ageHours: 0 })];
  await retried;
  await settled();
  assert.equal(entry().operation.metadata.name, "new");
  assert.equal(entry().operation.status.phase, "Blocked");
});

test("a removal on a later page of the list is seen", async () => {
  const { entry } = await mountProvider({
    pages: () => ({ 0: { items: [removal("other", "Succeeded", { nodeName: "worker-2" })], continue: "next" }, next: { items: [removal("mine", "Running")] } }),
    removeNode: refuse,
  });
  assert.equal(entry().operation.metadata.name, "mine");
});

test("each press asks under an ID of its own", async () => {
  const { progress, requestIDs } = await mountProvider({ pages: () => [{ items: [] }], removeNode: refuse });
  for (let press = 0; press < 2; press++) await progress().start(input).catch(() => undefined);
  assert.notEqual(requestIDs[0], requestIDs[1]);
  assert.match(requestIDs[0], /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/);
});

test("reading ended removals that no longer apply redraws nothing", async () => {
  const { progress } = await mountProvider({ pages: () => [{ items: [removal("ancient", "Failed", { ageHours: 48 })] }], removeNode: refuse });
  const before = progress().entries;
  progress().registerNodes("cluster", [{ name: "worker-9" }]);
  await settled();
  assert.equal(progress().entries, before);
});

test("a dismissed removal stays away while the server lists it, and a later one shows", async () => {
  let items = [removal("older", "Failed", { ageHours: 3 }), removal("old", "Failed")];
  const { drawer, entry, progress } = await mountProvider({ pages: () => [{ items }], removeNode: refuse });
  (await drawer()).onDismiss();
  progress().registerNodes("cluster", [{ name: "worker-9" }]);
  await settled();
  assert.equal(entry(), undefined);
  items = [...items, removal("new", "Blocked", { ageHours: 0 })];
  progress().registerNodes("cluster", []);
  await settled();
  assert.equal(entry().operation.metadata.name, "new");
});

test("a node refresh without a new cluster leaves the poller alone, which still sees removals started elsewhere", async () => {
  let items = [];
  let reads = 0;
  const { browser, entry, progress } = await mountProvider({ pages: () => (reads++, [{ items }]), removeNode: refuse });
  progress().registerClusters(["cluster"]);
  await settled();
  assert.equal(reads, 1);
  items = [removal("elsewhere", "Running", { ageHours: 0 })];
  [...browser.timers.values()].at(-1)();
  await settled();
  assert.equal(entry().operation.metadata.name, "elsewhere");
});

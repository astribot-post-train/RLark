import assert from "node:assert/strict";
import test from "node:test";
import * as cameraLatency from "../dist/test/astribot/lib/cameraLatency.js";
import * as format from "../dist/test/astribot/lib/format.js";
import * as displayName from "../dist/test/astribot/lib/displayName.js";
import * as nodeNetwork from "../dist/test/astribot/lib/nodeNetwork.js";
import * as stationDisplay from "../dist/test/astribot/lib/stationDisplay.js";
import * as nodeRestart from "../dist/test/astribot/lib/nodeRestart.js";
import * as nodeRestartText from "../dist/test/astribot/lib/nodeRestartText.js";
import * as robotHolder from "../dist/test/astribot/lib/robotHolder.js";
import * as rejoinObservations from "../dist/test/astribot/lib/rejoinObservations.js";
import * as nodeOperation from "../dist/test/astribot/lib/nodeOperation.js";
import * as readAllPages from "../dist/test/astribot/lib/readAllPages.js";
import * as dnsLabel from "../dist/test/astribot/lib/dnsLabel.js";
import * as robotRejoinTask from "../dist/test/astribot/lib/robotRejoinTask.js";
import * as robotRejoinTracks from "../dist/test/astribot/lib/robotRejoinTracks.js";
import * as randomUUID from "../dist/test/astribot/lib/randomUUID.js";
import * as stationKeys from "../dist/test/astribot/lib/stationKeys.js";
import { ApiError } from "../dist/test/api.js";
import * as nodeWorkloads from "../dist/test/utils/nodeWorkloads.js";
import { fakeWindow, loadModule, mountHook, pollingOn, settled } from "./react-hooks.mjs";

const bilingual = (zh) => (chinese, english) => (zh ? chinese : english);

const rejoin = (name, phase, hoursAgo) => ({
  metadata: { name: `join-rejoin-${name}`, creationTimestamp: new Date(Date.now() - hoursAgo * 3600_000).toISOString() },
  spec: { action: "Join", nodeName: "s1u-01", clusterID: "cluster", requestID: `rejoin-${name}` },
  status: { phase, conditions: [] },
});

function mountRejoin(operations, answer = () => rejoin("sent", "Pending", 0)) {
  const browser = fakeWindow();
  const reads = [];
  const station = (phase) => [{ metadata: { name: "s1u-01", namespace: "site" }, phase }];
  const props = { items: station("Offline") };
  const clusters = [{ id: "cluster" }];
  const api = {
    machinesApi: {
      list: async () => ({ items: [{ name: "m1", phase: "Joined", node_name: "s1u-01", machine_type: "Robot", cluster_id: "cluster" }] }),
      rejoin: async () => answer(),
    },
    stationsApi: {
      listNodeOperations: async () => ({ items: operations }),
      getNodeOperation: async (name) => {
        reads.push(name);
        const found = operations.find((operation) => operation.metadata.name === name);
        if (!found) throw new ApiError(404, "node operation not found");
        return found;
      },
    },
  };
  const mounted = mountHook("components/useRobotRejoin.ts", {
    "../../api": { ApiError },
    "../api": api,
    "../joiningApi": api,
    "../i18n": { bilingual },
    "../lib/robotRejoinRequest": loadModule("lib/robotRejoinRequest.ts", {
      "../api.js": api, "../joiningApi.js": api,
      "./dnsLabel.js": dnsLabel, "./format.js": format,
      "./errorBody.js": loadModule("lib/errorBody.ts", { "../../api.js": { ApiError } }),
      "./randomUUID.js": randomUUID,
      "./nodeOperation.js": nodeOperation,
      "./nodeOperationReads.js": loadModule("lib/nodeOperationReads.ts", { "../api.js": api, "./readAllPages.js": readAllPages }),
    }),
    "../lib/pollSerially": pollingOn(browser),
    "../lib/stationKeys": stationKeys,
    "../lib/stationDisplay": { stationPhase: (item) => item.phase, clusterForStation: () => clusters[0], stationRecoveryHint: () => "" },
    "../lib/robotRejoin": { assessRobotRejoin: () => ({ kind: "joined-offline" }) },
    "../lib/robotRejoinTask": robotRejoinTask,
    "../lib/robotRejoinTracks": robotRejoinTracks,
    "../lib/rejoinObservations": rejoinObservations,
  }, (module) => module.useRobotRejoin({
    items: props.items, clusters, siteDataState: "ready", now: Date.now(), zh: false,
    isRobotItem: () => true, stationOf: () => ({ siteDataState: "ready" }),
  }), { window: browser.window });
  const show = async (phase) => { props.items = station(phase); mounted.render(); await settled(); };
  const task = () => mounted.current.rejoinTasks["site/s1u-01"];
  return { ...browser, reads, show, task, submit: () => mounted.current.submitRobotRejoin(props.items[0], "site/s1u-01") };
}

// Fires each waiting timer once.
const runTimers = async (timers) => {
  for (const [id, step] of [...timers]) { timers.delete(id); step(); }
  await settled();
};

test("a finished rejoin goes once the robot is back, and does not explain its next time offline", async () => {
  const operations = [rejoin("one", "Running", 1)];
  const { show, task, timers } = mountRejoin(operations);
  await settled();
  assert.equal(task().operation.status.phase, "Running");
  operations[0] = rejoin("one", "Succeeded", 1);
  await runTimers(timers);
  assert.equal(task().operation.status.phase, "Succeeded");
  await show("Bound");
  assert.equal(task(), undefined);
  await show("Offline");
  assert.equal(task(), undefined);
});

test("a newer rejoin takes the place of an ended one", async () => {
  const operations = [rejoin("one", "Failed", 2)];
  const { show, task } = mountRejoin(operations);
  await settled();
  assert.equal(task().operation.metadata.name, "join-rejoin-one");
  operations.push(rejoin("two", "Running", 0));
  await show("Offline");
  assert.equal(task().operation.metadata.name, "join-rejoin-two");
});

test("a rejoin that never appeared is given up and no longer read", async () => {
  const { submit, task, timers, reads } = mountRejoin([]);
  await settled();
  submit();
  await settled();
  for (let round = 0; round < 12; round++) await runTimers(timers);
  assert.match(task().error, /was not readable/);
  assert.equal(timers.size, 0);
  assert.equal(reads.length, 10);
});

test("a refused rejoin takes up the one under way, and says why when there is none", async () => {
  const operations = [];
  const { submit, task } = mountRejoin(operations, () => {
    throw new ApiError(409, "a rejoin is in progress", { code: "REJOIN_IN_PROGRESS" });
  });
  await settled();
  submit();
  assert.equal(task(), undefined);
  await settled();
  assert.equal(task().error, "Rejoin was not submitted: a rejoin is in progress");
  operations.push(rejoin("one", "Running", 0));
  submit();
  await settled();
  assert.equal(task().operation.metadata.name, "join-rejoin-one");
});

test("the receipt of a takeover gives way to the robot's own state", async () => {
  const props = {
    node: { metadata: { name: "s1u-01", namespace: "site", labels: { "rlark.io/robot-holder": "vendor" } } },
    machine: undefined,
  };
  const mounted = mountHook("components/RobotHolderSwitch.tsx", {
    "../api": { stationsApi: { setRobotHolder: async () => undefined } },
    "../lib/displayName": displayName, "../lib/stationKeys": stationKeys, "../lib/robotHolder": robotHolder, "../i18n": { bilingual },
  }, (module) => module.RobotHolderSwitch({ ...props, zh: false }));
  const children = () => mounted.current.props.children;
  const line = () => children()[1].props.children;
  const press = async (button) => {
    button.props.onClick();
    await settled();
    // The question's answer: yes.
    children().at(-1).props.onAnswer(true);
    await settled();
    assert.equal(line(), "Takeover sent");
  };
  const stops = async (operation) => {
    props.machine = { holder: "rlark", phase: "Admitted", problem: "NodeUnreachable", message: "no route", operation };
    mounted.render();
    await settled();
    assert.equal(line(), "Takeover stopped: no route");
  };
  await press(children()[0]);
  await stops("takeover-1");
  // A retry that stops again for the same reason before the next read.
  await press(children()[2]);
  await stops("takeover-2");
});

test("the robots' keys say why they are missing, except to one who may not read them", async () => {
  const drawn = async (failure) => {
    const mounted = mountHook("components/RobotSSHKeys.tsx", {
      "../../api.js": { ApiError },
      "../api.js": { robotSSHApi: { list: async () => { throw failure; }, text: async () => "" } },
      "../i18n.js": { bilingual },
    }, (module) => module.RobotSSHKeys({ zh: false }));
    await settled();
    return mounted.current;
  };
  assert.equal(await drawn(new ApiError(403, "forbidden")), null);
  assert.match((await drawn(new ApiError(502, "Station API request failed"))).props.children.join(""), /Station API request failed/);
});

test("the card's stream writes its rate, its frame age and why it is refused, and leaves its last frame as the still", async () => {
  const clock = { now: 1000 };
  const browser = fakeWindow();
  const frames = [];
  const revoked = [];
  const kept = [];
  const keepShot = (view, shot) => kept.push([view, shot.url, shot.age]);
  const image = { src: "", removeAttribute() { this.src = ""; } };
  const metrics = { textContent: "" };
  const label = { textContent: "", title: "" };
  let preview;
  const props = { streaming: true };
  const globals = {
    document: { hidden: false },
    performance: { now: () => clock.now },
    URL: { revokeObjectURL: (url) => revoked.push(url) },
    window: { ...browser.window, requestAnimationFrame: (paint) => frames.push(paint), cancelAnimationFrame: () => {} },
  };
  const mounted = mountHook("components/useCameraMjpegStream.ts", {
    "../i18n": { bilingual },
    "../lib/cameraRequests": { cameraStreamPath: () => "/stream", cameraFramePath: () => "/head.jpg" },
    "../lib/format": format,
    "../lib/cameraPreview": { openCameraPreview: (options) => { preview = options; return () => options.onDisconnected(""); } },
    "../lib/liveFrames": loadModule("lib/liveFrames.ts", {}, globals),
  }, (module) => module.useCameraMjpegStream({
    ...props, node: "s1u-01", namespace: "site", streamView: "head", bigName: "Head", fps: 5, zh: false, load: undefined,
    bigImage: { current: image }, metrics: { current: metrics }, measuredFps: { current: label },
    keepShot, stillsLabel: { text: "Stills", title: "why there is no stream" },
  }), globals);
  const draw = () => frames.splice(0).forEach((paint) => paint());

  preview.onDisconnected("stream limit reached");
  assert.equal(label.textContent, "Snapshots");
  assert.match(label.title, /did not start: stream limit reached/);

  for (const url of ["one", "two", "three"]) {
    preview.onFrame(url, { ageSeconds: 0.2, fetchMs: 30, receivedAt: clock.now });
    clock.now += 500;
  }
  draw();
  assert.equal(metrics.textContent, "Head · Frame age 200 ms · Fetch 30 ms");
  assert.equal(image.src, "three");
  assert.deepEqual(revoked, ["one"]);
  for (const tick of browser.timers.values()) tick();
  assert.equal(label.textContent, "Measured 1.3 FPS");
  clock.now += 10000;
  for (const tick of browser.timers.values()) tick();
  assert.match(metrics.textContent, /Stale frame$/);
  await settled();
  assert.equal(mounted.current, true);
  preview.onHidden();
  assert.equal(metrics.textContent, "");
  preview.onFrame("four", { ageSeconds: 0.1, fetchMs: 30, receivedAt: clock.now });

  props.streaming = false;
  mounted.render();
  assert.deepEqual(kept, [["head", "four", 0.1]]);
  assert.deepEqual(revoked, ["one", "two", "three"]);
  assert.equal(image.src, "");
  assert.deepEqual(label, { textContent: "Stills", title: "why there is no stream" });
  assert.equal(browser.timers.size, 0);
});

test("the dialog's stream gives its measured rate, starts it anew after an interruption, and frees its pictures", async () => {
  const clock = { now: 1000 };
  const browser = fakeWindow();
  const revoked = [];
  const performance = { now: () => clock.now };
  const URL = { revokeObjectURL: (url) => url && revoked.push(url) };
  const props = { streaming: true };
  let stream;
  let stopped = 0;
  const mounted = mountHook("components/useCameraDialogMedia.ts", {
    "../lib/cameraRequests": { cameraStreamPath: () => "/stream" },
    "../lib/cameraPreview": { playCameraStream: (_path, events) => { stream = events; return () => { stopped++; events.onStopped(""); }; } },
    "../lib/liveFrames": loadModule("lib/liveFrames.ts", {}, { performance, URL }),
  }, (module) => module.useCameraDialogMedia({ node: "s1u-01", namespace: "site", view: "head" }, { fps: 15, wantsStills: false, ...props }), { performance, URL, window: { ...browser.window, cancelAnimationFrame() {} } });
  const tick = async () => { for (const step of browser.timers.values()) step(); await settled(); };

  await tick();
  assert.equal(mounted.current.actualFps, null);
  for (const url of ["one", "two", "three"]) {
    stream.onFrame(url, { capturedAtMs: 5, receivedAt: clock.now });
    clock.now += 500;
  }
  await tick();
  assert.equal(mounted.current.frame.url, "three");
  assert.equal(mounted.current.actualFps.toFixed(1), "1.3");
  assert.deepEqual(revoked, ["one"]);

  stream.onDisconnected("stream limit reached");
  await tick();
  assert.deepEqual([mounted.current.actualFps, mounted.current.reconnecting, mounted.current.refusal], [null, true, "stream limit reached"]);
  stream.onFrame("four", { receivedAt: clock.now });
  await settled();
  assert.equal(mounted.current.reconnecting, false);

  props.streaming = false;
  mounted.render();
  assert.equal(stopped, 1);
  assert.deepEqual(revoked, ["one", "two", "three", "four"]);
  assert.equal(browser.timers.size, 0);
});

test("a card asks for each view's still in turn, keeps the last one when a fetch fails, and stops with the card", async () => {
  const browser = fakeWindow();
  const asked = [];
  const signals = [];
  const failing = new Set();
  const props = { previewActive: true };
  const document = { hidden: false };
  const mounted = mountHook("components/useCameraSnapshots.ts", {
    "../lib/cameraMediaScheduler": { nextSnapshotDelayMs: () => 5000 },
    "../lib/cameraRequests": { cameraFramePath: (_node, _namespace, view) => view },
    "../lib/cameraPreview": { fetchCameraSnapshot: async (_load, view, signal) => {
      asked.push(view);
      signals.push(signal);
      if (failing.has(view)) throw new Error("no frame");
      return { url: `${view}-${asked.length}` };
    } },
    "../lib/pollSerially": pollingOn(browser),
  }, (module) => module.useCameraSnapshots({
    cells: [{ view: "head" }, { view: "torso" }], node: "s1u-01", namespace: "site", snapshotKey: "head,torso", load: undefined, ...props,
  }), { document, performance, window: browser.window, URL: { revokeObjectURL() {} } });
  const tick = async () => {
    for (const [id, step] of [...browser.timers]) { browser.timers.delete(id); step(); }
    await settled();
  };
  const shown = () => [mounted.current.frames.head?.url, mounted.current.frames.torso?.url];
  await tick();
  assert.deepEqual(asked, ["head", "torso"]);
  assert.deepEqual(shown(), ["head-1", "torso-2"]);
  failing.add("head");
  await tick();
  assert.deepEqual(shown(), ["head-1", "torso-4"]);
  document.hidden = true;
  await tick();
  assert.equal(asked.length, 4);
  props.previewActive = false;
  mounted.render();
  assert.equal(signals.at(-1).aborted, true);
  assert.equal(browser.timers.size, 0);
});

function mountRestart(node, answer = () => {}) {
  const browser = fakeWindow();
  const sent = [];
  const reloads = [];
  const mounted = mountHook("components/useNodeRestart.ts", (react) => ({
    "../../api": { ApiError },
    "../../backend": { nodesApi: { get: async () => node.answer() } },
    "../api": { stationsApi: { requestRestart: async (...request) => { sent.push(request); answer(); } } },
    "../i18n": { bilingual },
    "../lib/nodeRestart": nodeRestart,
    "../lib/nodeRestartText": nodeRestartText,
    "../lib/randomUUID": randomUUID,
    "./useTrackedRequests": loadModule("components/useTrackedRequests.ts", { react }, { window: browser.window }),
  }), (module) => module.useNodeRestart(false, () => reloads.push(1)), { performance: { now: () => 0 } });
  const tick = async () => {
    for (const [id, step] of [...browser.timers]) { browser.timers.delete(id); step(); }
    await settled();
  };
  const start = async () => {
    await mounted.current.start({ key: "site/s1u-01", node: "s1u-01", namespace: "site", nodeUID: "uid-1" });
    await settled();
  };
  return { sent, reloads, tick, start, request: () => mounted.current.requests["site/s1u-01"], message: () => mounted.current.message };
}

const restartNode = (uid, requestID, state) => ({
  metadata: {
    name: "s1u-01", namespace: "site", resourceVersion: "7",
    labels: requestID ? { "rlark.io/restart-request": requestID } : {},
    annotations: state ? { "rlark.io/restart-request-state": JSON.stringify({ profile: requestID, ...state }) } : {},
  },
  status: { kubernetesNodeUID: uid },
});

test("a restart is written once to the machine the record is bound to, and followed to its end", async () => {
  const node = { answer: () => restartNode("uid-1") };
  const { sent, reloads, tick, start, request } = mountRestart(node);
  await start();
  const requestID = request().requestID;
  assert.deepEqual(sent, [["s1u-01", "site", requestID, "7", "uid-1"]]);
  assert.equal(request().phase, "submitted");
  node.answer = () => { throw new ApiError(502, "unreachable"); };
  await tick();
  assert.equal(request().phase, "submitted");
  node.answer = () => restartNode("uid-1", requestID, { said: "rebooting" });
  await tick();
  assert.deepEqual([request().phase, request().waiting], ["acting", "rebooting"]);
  const before = reloads.length;
  node.answer = () => restartNode("uid-1", requestID, { done: "2026-01-01T00:00:00Z" });
  await tick();
  assert.deepEqual([request().phase, request().doneAt], ["done", "2026-01-01T00:00:00Z"]);
  assert.equal(reloads.length, before + 1);
});

test("a restart is not written to a replaced machine or over an unfinished request, and a replacement ends the watch", async () => {
  const node = { answer: () => restartNode("uid-2") };
  const { sent, tick, start, request, message } = mountRestart(node);
  await start();
  assert.match(message(), /does not match the station record's uid-1/);
  node.answer = () => restartNode("uid-1", "ui-other");
  await start();
  assert.match(message(), /unfinished restart request ui-other \(submitted\)/);
  assert.equal(sent.length, 0);
  node.answer = () => restartNode("uid-1");
  await start();
  assert.equal(sent.length, 1);
  node.answer = () => restartNode("uid-2");
  await tick();
  assert.equal(request().phase, "failed");
  assert.match(request().error, /no longer matches the record's uid-1/);
});

test("a restart the Gateway refuses goes from the card after a while, and the page keeps the reason", async () => {
  const { tick, start, request, message } = mountRestart({ answer: () => restartNode("uid-1") }, () => { throw new ApiError(409, "conflict"); });
  await start();
  assert.equal(request().phase, "failed");
  assert.match(request().error, /not retried automatically/);
  await tick();
  assert.equal(request(), undefined);
  assert.match(message(), /not retried automatically/);
});

test("a camera opened again shows its latency from the last clock sample, and keeps measuring the clock", async () => {
  const browser = fakeWindow();
  const clock = { now: 1000 };
  const delays = [];
  const props = { streaming: true };
  let asked = 0;
  const document = { hidden: false, addEventListener() {}, removeEventListener() {} };
  const setTimeout = (callback, delay) => { delays.push(delay); return browser.window.setTimeout(callback); };
  const mounted = mountHook("components/useCameraClock.ts", {
    "../../api": { requestJson: async () => { asked++; return { clock: { received_ms: 5000, sent_ms: 5000 } }; } },
    "../lib/cameraRequests": { camerasPath: () => "/cameras" },
    "../lib/cameraLatency": cameraLatency,
    "../lib/pollSerially": pollingOn({ window: { ...browser.window, setTimeout } }, document),
  }, (module) => module.useCameraClock("s1u-01", "site", props.streaming), {
    AbortSignal, performance: { now: () => clock.now },
  });
  await settled();
  assert.equal(asked, 3);

  props.streaming = false;
  mounted.render();
  assert.equal(browser.timers.size, 0);
  clock.now += 10000;
  props.streaming = true;
  mounted.render();
  assert.equal(mounted.current.current.sampledAt, 1000);
  assert.deepEqual(delays, [15000, 5000]);

  clock.now += 5000;
  for (const [id, step] of [...browser.timers]) { browser.timers.delete(id); step(); }
  await settled();
  assert.equal(asked, 6);
  assert.equal(mounted.current.current.sampledAt, 16000);
  assert.equal(browser.timers.size, 1);
});

test("the node search finds the nodes that run a task", () => {
  const nodes = ["a", "b"].map((name) => ({ metadata: { name: `node-${name}`, namespace: "agent" }, spec: {} }));
  const mounted = mountHook("components/useNodeBrowserFilters.ts", {
    "../../utils/nodes": { categoryLabels: new Proxy({}, { get: () => ({ zh: "", en: "" }) }), getNodeCategories: () => ["edge"], getNodeLocation: () => "" },
    "../../utils/nodeVisibility": { getNodeAllLabels: () => ({}), NODE_CATEGORIES: [] },
    "../../utils/nodeWorkloads": nodeWorkloads,
    "../lib/nodeRole": { isControlPlaneLabels: () => false },
    "../i18n": { bilingual }, "../lib/displayName": displayName, "../lib/nodeNetwork": nodeNetwork, "../lib/stationDisplay": stationDisplay,
    "../lib/stationKeys": stationKeys,
  }, (module) => module.useNodeBrowserFilters({
    nodes, clusters: [], nodeWorkloads: { "agent/node-b": { jobs: ["train-pick"], workers: 1 } }, nodeNetworks: {},
    c: { status: {} }, zh: false, initialCategory: "all", initialQuery: "train-pick",
  }));
  assert.deepEqual(mounted.current.filteredNodes.map((node) => node.metadata.name), ["node-b"]);
});

test("the IAM page asks again on a retry, and signs in and out of a console without the portal", async () => {
  const ann = { id: "u1", username: "ann", displayName: "Ann", role: "admin", disabled: false, createdAt: "", lastLoginAt: null };
  let me = async () => { throw new ApiError(502, "unreachable"); };
  const told = [];
  const stored = new Map();
  const iamApi = {
    me: () => me(),
    login: async () => ({ ok: true, token: "t", role: "admin", user: ann }),
    logout: async () => { throw new ApiError(401, "not signed in"); },
    sessions: async () => [{ id: "s1", current: true }],
    userDirectory: async () => ({ users: [{ id: "u1", username: "ann" }, { id: "u2", username: "bob" }], stationOperatorEnabled: true }),
    audit: async () => [{ id: "1" }],
  };
  const sessionStorage = { getItem: (key) => stored.get(key) ?? null };
  const browser = { addEventListener() {}, removeEventListener() {} };
  const shared = {
    "../../api": { ApiError, AUTH_TOKEN_KEY: "token", clearAuthSession: () => stored.clear() },
    "./api": { iamApi, standardRoles: ["admin"] },
    "./i18n": { iamText: (_, key) => key },
    "./portal": { iamPortalEnabled: () => false, persistNativeSession: (token) => stored.set("token", token) },
  };
  const mounted = mountHook("iam/useIamSession.ts", (react) => ({
    ...shared,
    "./useStandaloneSignIn": loadModule("iam/useStandaloneSignIn.ts", { react, ...shared }, { document: browser, window: browser, sessionStorage }),
  }), (module) => module.useIamSession(false, {
    onSignedIn: (user) => told.push(`in ${user.id}`), onSignedOut: () => told.push("out"),
    onPasswordChanged: () => told.push("password"),
  }), { window: browser });
  const session = () => mounted.current;
  // The sign-in form as the page shows it now.
  const openForm = () => mountHook("iam/useLoginForm.ts", shared, (module) => module.useLoginForm(false, session().signIn));

  await settled();
  assert.deepEqual([session().sessionChecked, session().apiLoading, session().apiError, session().currentUser], [true, false, "unreachable", null]);

  me = async () => { throw new ApiError(401, "not signed in"); };
  stored.set("token", "old");
  session().retrySession();
  await settled();
  assert.deepEqual([session().apiError, openForm().current.error, stored.size], ["", "loginExpired", 0]);

  const form = openForm();
  form.current.setName("ann");
  form.current.setPassword("secret");
  await settled();
  await form.current.signIn({ preventDefault() {} });
  await settled();
  assert.equal(session().currentUser.username, "ann");
  assert.deepEqual([session().users.length, session().events.length, session().currentSessionId], [2, 1, "s1"]);
  assert.deepEqual([session().stationOperatorEnabled, form.current.password, stored.get("token")], [true, "", "t"]);

  assert.deepEqual([openForm().current.name, openForm().current.error], ["ann", ""]);

  session().passwordChanged("bob");
  await settled();
  assert.deepEqual([session().currentUser, openForm().current.name, stored.size], [null, "bob", 0]);

  await session().signOut();
  await settled();
  assert.deepEqual([session().currentUser, openForm().current.name, session().apiError, stored.size], [null, "", "", 0]);
  assert.deepEqual(told, ["in u1", "password", "out"]);
});

test("the node page reads the Machines for an administrator alone", () => {
  const asked = (role) => {
    let enabled;
    mountHook("components/NodeResourceBrowser.tsx", {
      "../../api": { hasAuthSession: (wanted) => wanted === role },
      "../../components/shared": { useColumnFilter: () => ({}) },
      "../i18n": { bilingual },
      "../lib/nodeNetwork": nodeNetwork, "../lib/stationKeys": stationKeys,
      "./useRemovalSync": { useRemovalSync: () => ({ activeRemovals: [] }) },
      "./useNodeBrowserFilters": { useNodeBrowserFilters: () => ({ pagedNodes: [], filteredNodes: [], filters: [], tabs: [] }) },
      "./useNodeNetworks": { useNodeNetworks: () => ({}) },
      "./useRobotMachines": { useRobotMachines: (on) => { enabled = on; return { machines: {}, lan: {} }; } },
    }, (module) => module.NodeResourceBrowser({
      nodes: [{ metadata: { name: "s1u-01", namespace: "site" } }], clusters: [], copy: { nav: {}, clusters: {}, common: {} },
    }));
    return enabled;
  };
  assert.equal(asked("admin"), true);
  assert.equal(asked("user"), false);
});

test("the account menu signs out through the IAM page while that is open, and by itself otherwise", () => {
  let signedOut = 0;
  let cleanup;
  const { useStandaloneSession, signOutOfOpenIamPage } = loadModule("iam/useStandaloneSignIn.ts", {
    react: { useEffect: (effect) => { cleanup = effect(); }, useState: (initial) => [initial, () => {}] },
  });
  assert.equal(signOutOfOpenIamPage(), false);
  useStandaloneSession({ run: async () => { signedOut++; } });
  assert.equal(signOutOfOpenIamPage(), true);
  assert.equal(signedOut, 1);
  cleanup();
  assert.equal(signOutOfOpenIamPage(), false);
});

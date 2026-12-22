import assert from "node:assert/strict";
import test from "node:test";
import * as cameras from "../dist/test/astribot/lib/cameras.js";
import * as displayName from "../dist/test/astribot/lib/displayName.js";
import * as nodeNetwork from "../dist/test/astribot/lib/nodeNetwork.js";
import * as robotHolder from "../dist/test/astribot/lib/robotHolder.js";
import * as robotRejoinTask from "../dist/test/astribot/lib/robotRejoinTask.js";
import { ApiError } from "../dist/test/api.js";
import { fakeWindow, mountHook, settled } from "./react-hooks.mjs";

const bilingual = (zh) => (chinese, english) => (zh ? chinese : english);

const rejoin = (name, phase, hoursAgo) => ({
  metadata: { name: `join-rejoin-${name}`, creationTimestamp: new Date(Date.now() - hoursAgo * 3600_000).toISOString() },
  spec: { action: "Join", nodeName: "s1u-01", clusterID: "cluster", requestID: `rejoin-${name}` },
  status: { phase, conditions: [] },
});

function mountRejoin(operations) {
  const browser = fakeWindow();
  const reads = [];
  const station = (phase) => [{ metadata: { name: "s1u-01", namespace: "site" }, phase }];
  const props = { items: station("Offline") };
  const clusters = [{ id: "cluster" }];
  const mounted = mountHook("components/useRobotRejoin.ts", {
    "../../api": { ApiError },
    "../api": {
      machinesApi: {
        list: async () => ({ items: [{ name: "m1", phase: "Joined", node_name: "s1u-01", machine_type: "Robot", cluster_id: "cluster" }] }),
        rejoin: async () => rejoin("sent", "Pending", 0),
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
    },
    "../lib/stationDisplay": { stationPhase: (item) => item.phase, clusterForStation: () => clusters[0], stationRecoveryHint: () => "" },
    "../lib/robotRejoin": { assessRobotRejoin: () => ({ kind: "joined-offline" }) },
    "../lib/robotRejoinTask": robotRejoinTask,
  }, (module) => module.useRobotRejoin({
    items: props.items, clusters, siteDataState: "ready", siteDataStateOf: () => "ready", now: Date.now(), zh: false,
    isRobotItem: () => true, siteNodeOf: () => undefined, admissionOf: () => undefined, labelsOf: () => undefined,
  }), { window: browser.window });
  const show = async (phase) => { props.items = station(phase); mounted.render(); await settled(); };
  const task = () => mounted.current.rejoinTasks["site/s1u-01"];
  return { ...browser, reads, show, task, submit: () => mounted.current.submitRobotRejoin(props.items[0], "site/s1u-01") };
}

test("a finished rejoin goes once the robot is back, and does not explain its next time offline", async () => {
  const operations = [rejoin("one", "Running", 1)];
  const { show, task, timers } = mountRejoin(operations);
  await settled();
  assert.equal(task().operation.status.phase, "Running");
  operations[0] = rejoin("one", "Succeeded", 1);
  for (const tick of [...timers.values()]) tick();
  await settled();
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
  for (let round = 0; round < 12; round++) {
    for (const tick of [...timers.values()]) tick();
    await settled();
  }
  assert.match(task().error, /was not readable/);
  assert.equal(timers.size, 0);
  assert.equal(reads.length, 10);
});

test("the receipt of a takeover gives way to the robot's own state", async () => {
  const props = {
    node: { metadata: { name: "s1u-01", namespace: "site", labels: { "rlark.io/robot-holder": "vendor" } } },
    machine: undefined,
  };
  const mounted = mountHook("components/RobotHolderSwitch.tsx", {
    "../api": { stationsApi: { setRobotHolder: async () => undefined } },
    "../lib/displayName": displayName, "../lib/nodeNetwork": nodeNetwork, "../lib/robotHolder": robotHolder, "../i18n": { bilingual },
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
  const mounted = mountHook("components/useCameraWallMedia.ts", {
    "../i18n": { bilingual },
    "../lib/cameras": { ...cameras, cameraStreamPath: () => "/stream", cameraFramePath: () => "/head.jpg" },
    "../lib/cameraPreview": { openCameraPreview: (options) => { preview = options; return () => options.onDisconnected(""); } },
  }, (module) => module.useCameraMjpegStream({
    ...props, node: "s1u-01", namespace: "site", streamView: "head", bigName: "Head", fps: 5, zh: false, load: undefined,
    bigImage: { current: image }, metrics: { current: metrics }, measuredFps: { current: label }, cameraClock: { current: undefined },
    keepShot,
  }), {
    document: { hidden: false },
    performance: { now: () => clock.now },
    URL: { revokeObjectURL: (url) => revoked.push(url) },
    window: { ...browser.window, requestAnimationFrame: (paint) => frames.push(paint), cancelAnimationFrame: () => {} },
  });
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

  props.streaming = false;
  mounted.render();
  assert.deepEqual(kept, [["head", "three", 0.2]]);
  assert.deepEqual(revoked, ["one", "two"]);
  assert.equal(image.src, "");
  assert.equal(label.textContent, "Snapshots");
  assert.equal(browser.timers.size, 0);
});

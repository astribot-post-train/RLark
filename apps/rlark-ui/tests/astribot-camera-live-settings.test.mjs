import assert from "node:assert/strict";
import test from "node:test";
import { createCameraMediaScheduler } from "../dist/test/astribot/lib/cameraMediaScheduler.js";
import {
  liveStreamLimit, saveCameraFps, savedCameraFps, savedLiveStreamChoice, saveLiveStreamChoice,
} from "../dist/test/astribot/lib/cameraLiveSettings.js";

test("the live-stream maximum and the rate are remembered per viewer, and a blocked or foreign storage is the default", () => {
  const store = new Map();
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: {
    getItem: (key) => store.get(key) ?? null, setItem: (key, value) => store.set(key, value) } });
  assert.deepEqual([savedLiveStreamChoice(), savedCameraFps()], [3, 5]);
  saveLiveStreamChoice("all");
  saveCameraFps(15);
  assert.deepEqual([savedLiveStreamChoice(), savedCameraFps()], ["all", 15]);
  saveLiveStreamChoice(6);
  assert.equal(savedLiveStreamChoice(), 6);
  for (const key of store.keys()) store.set(key, "7");
  assert.deepEqual([savedLiveStreamChoice(), savedCameraFps()], [3, 5]);
  Object.defineProperty(globalThis, "localStorage", { configurable: true, get() { throw new Error("blocked"); } });
  assert.deepEqual([savedLiveStreamChoice(), savedCameraFps()], [3, 5]);
  saveCameraFps(30);
});

test("all is every robot on the page up to what the Gateway lets one viewer, and takes effect on open cards", () => {
  assert.deepEqual([[6, 2], ["all", 0], ["all", 7], ["all", 48]].map(([choice, robots]) => liveStreamLimit(choice, robots)), [6, 1, 7, 12]);
  const scheduler = createCameraMediaScheduler();
  const live = new Set();
  for (let card = 0; card < 7; card++) scheduler.acquire(`card:${card}`, "card", (granted) => granted ? live.add(card) : live.delete(card));
  assert.equal(live.size, 3);
  scheduler.setMaxLiveStreams(liveStreamLimit("all", 7));
  assert.equal(live.size, 7);
  scheduler.setMaxLiveStreams(liveStreamLimit(1, 7));
  assert.deepEqual([...live], [0]);
});

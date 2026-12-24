import assert from "node:assert/strict";
import test from "node:test";
import { CameraMediaScheduler } from "../dist/test/astribot/lib/cameraMediaScheduler.js";

test("higher priorities preempt, and release wakes the highest priority FIFO waiter", () => {
  const scheduler = new CameraMediaScheduler(1);
  const changes = new Map();
  const add = (id, priority) => scheduler.acquire(id, priority, (active) => changes.set(id, active));
  const releaseCard = add("card", "card");
  const releasePinned = add("pinned", "pinned");
  assert.deepEqual(scheduler.activeIds(), ["pinned"]);
  assert.equal(changes.get("card"), false);
  add("later", "card");
  releasePinned();
  assert.deepEqual(scheduler.activeIds(), ["card"]);
  releaseCard();
  assert.deepEqual(scheduler.activeIds(), ["later"]);
});

test("budget changes notify demotions and promote queued entries", () => {
  const scheduler = new CameraMediaScheduler(2);
  const changes = {};
  const releases = ["a", "b", "c"].map((id) => scheduler.acquire(id, "card", (active) => { changes[id] = active; }));
  assert.equal(scheduler.activeIds().length, 2);
  scheduler.setMaxLiveStreams(1);
  assert.equal(scheduler.activeIds().length, 1);
  scheduler.setMaxLiveStreams(3);
  assert.equal(scheduler.activeIds().length, 3);
  assert.equal(changes.c, true);
  releases.forEach((release) => release());
});

test("reacquiring an ID grants the new lease and fences the old release", () => {
  const scheduler = new CameraMediaScheduler(1);
  const old = [];
  const replacement = [];
  const waiter = [];
  const releaseOld = scheduler.acquire("same", "card", (active) => old.push(active));
  scheduler.acquire("waiter", "card", (active) => waiter.push(active));
  const releaseReplacement = scheduler.acquire("same", "card", (active) => replacement.push(active));

  assert.deepEqual(old, [true, false]);
  assert.deepEqual(replacement, [true]);
  releaseOld();
  assert.deepEqual(scheduler.activeIds(), ["same"]);
  assert.deepEqual(waiter, []);
  releaseReplacement();
  assert.deepEqual(replacement, [true, false]);
  assert.deepEqual(scheduler.activeIds(), ["waiter"]);
  assert.deepEqual(waiter, [true]);
});

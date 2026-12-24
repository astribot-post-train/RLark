import assert from "node:assert/strict";
import test from "node:test";
import { pollSerially, pollWhileVisible } from "../../dist/test/astribot/lib/pollSerially.js";

const answered = () => new Promise((resolve) => setImmediate(resolve));

test("each read waits for the one before it and for the delay that one answered, until one answers nothing", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const answers = [];
  pollSerially(() => new Promise((answer) => answers.push(answer)));
  assert.equal(answers.length, 1);
  t.mock.timers.tick(60_000);
  assert.equal(answers.length, 1);
  answers[0](3000);
  await answered();
  t.mock.timers.tick(2999);
  assert.equal(answers.length, 1);
  t.mock.timers.tick(1);
  assert.equal(answers.length, 2);
  answers[1]();
  await answered();
  t.mock.timers.tick(60_000);
  assert.equal(answers.length, 2);
});

test("stopping aborts the read under way and lets none follow, not even the first", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const signals = [];
  const read = async (signal) => (signals.push(signal), 1000);
  pollSerially(read, 800)();
  t.mock.timers.tick(800);
  assert.equal(signals.length, 0);
  const stop = pollSerially(read, 800);
  t.mock.timers.tick(800);
  assert.equal(signals.length, 1);
  stop();
  assert.equal(signals[0].aborted, true);
  await answered();
  t.mock.timers.tick(60_000);
  assert.equal(signals.length, 1);
});

test("a poll that follows the tab stops while it is hidden, and starts at once when it is shown", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const page = new EventTarget();
  const show = (shown) => { page.hidden = !shown; page.dispatchEvent(new Event("visibilitychange")); };
  globalThis.document = page;
  t.after(() => { delete globalThis.document; });
  const signals = [];
  let stops = 0;
  const poll = () => pollWhileVisible(async (signal) => (signals.push(signal), 1000), { firstDelayMs: 800, onStop: () => stops++ });

  page.hidden = false;
  let stop = poll();
  t.mock.timers.tick(799);
  assert.equal(signals.length, 0);
  t.mock.timers.tick(1);
  assert.equal(signals.length, 1);
  show(false);
  assert.deepEqual([signals[0].aborted, stops], [true, 1]);
  await answered();
  t.mock.timers.tick(60_000);
  assert.equal(signals.length, 1);
  show(true);
  show(true);
  assert.equal(signals.length, 2);
  stop();
  assert.deepEqual([signals[1].aborted, stops], [true, 2]);
  show(true);
  assert.equal(signals.length, 2);

  page.hidden = true;
  stop = poll();
  t.mock.timers.tick(60_000);
  assert.equal(signals.length, 2);
  show(true);
  assert.equal(signals.length, 3);
  show(false);
  stop();
  assert.equal(stops, 3);
});

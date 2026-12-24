import assert from "node:assert/strict";
import test from "node:test";
import { pollSerially } from "../../dist/test/astribot/lib/pollSerially.js";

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

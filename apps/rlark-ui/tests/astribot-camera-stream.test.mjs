import assert from "node:assert/strict";
import test, { mock } from "node:test";
import { openCameraPreview } from "../dist/test/astribot/lib/cameraPreview.js";
import { cameraFrames, parseCameraFrame, sameCameraFrame } from "../dist/test/astribot/lib/cameraStream.js";
import { cameraStreamPath, readCameraAge } from "../dist/test/astribot/lib/cameraRequests.js";
import { formatMilliseconds } from "../dist/test/astribot/lib/format.js";

import { cameraClockSample, cameraDisplayLatency } from "../dist/test/astribot/lib/cameraLatency.js";

const message = (body, captureHeader = "") => {
  const bytes = Buffer.concat([Buffer.from(`Content-Type: image/jpeg\r\nX-Age-Seconds: 0.18\r\n${captureHeader}\r\n`), body]);
  return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.length);
};

class FakeSocket {
  static opened = [];
  sent = 0;
  closed = false;
  constructor(url) { this.url = url; FakeSocket.opened.push(this); }
  send() { this.sent++; }
  close() { this.closed = true; }
}
globalThis.WebSocket = FakeSocket;
globalThis.location = { protocol: "https:", host: "console.test:8443" };

test("a live stream is a WebSocket of frames, and the next is asked for once one was taken", async () => {
  const frames = cameraFrames("/stream?fps=5", new AbortController().signal);
  const first = frames.next();
  const socket = FakeSocket.opened.at(-1);
  assert.equal(socket.url, "wss://console.test:8443/stream?fps=5");
  const jpegs = [Buffer.from("jpeg\r\n\r\n--s1ucamera"), Buffer.from("new jpeg")];
  socket.onmessage({ data: message(jpegs[0], "X-Camera-Capture-Ms: 1795000000000.123\r\n") });
  socket.onmessage({ data: message(jpegs[1]) });
  const { value: one } = await first;
  assert.equal(socket.sent, 0);
  const { value: two } = await frames.next();
  assert.equal(socket.sent, 1);
  assert.deepEqual([one, two].map((frame) => Buffer.from(frame.jpeg)), jpegs);
  assert.deepEqual([one, two].map((frame) => frame.capturedAtMs), [1795000000000.123, undefined]);
  // The service's reported age travels with each frame so the card can show it without a second request.
  assert.deepEqual([one, two].map((frame) => frame.ageSeconds), [0.18, 0.18]);
  assert.equal(sameCameraFrame(undefined, one.jpeg), false);
  assert.equal(sameCameraFrame(one.jpeg, parseCameraFrame(message(jpegs[0])).jpeg), true);
  assert.equal(sameCameraFrame(one.jpeg, two.jpeg), false);
  await frames.return();
  assert.equal(socket.closed, true);
});

test("a refused, ended or aborted stream ends and a broken frame fails, so the preview can retry", async () => {
  const refused = cameraFrames("/stream", new AbortController().signal);
  const none = refused.next();
  FakeSocket.opened.at(-1).onclose({ code: 1006, reason: "" });
  assert.equal((await none).done, true);

  const unanswered = cameraFrames("/stream", new AbortController().signal).next();
  FakeSocket.opened.at(-1).onclose({ code: 4504, reason: "the robot did not answer within 5s" });
  await assert.rejects(unanswered, /the robot did not answer within 5s/);

  const controller = new AbortController();
  const waiting = cameraFrames("/stream", controller.signal).next();
  controller.abort();
  assert.equal((await waiting).done, true);
  assert.equal(FakeSocket.opened.at(-1).closed, true);

  const broken = cameraFrames("/stream", new AbortController().signal).next();
  FakeSocket.opened.at(-1).onmessage({ data: new ArrayBuffer(8) });
  await assert.rejects(broken, /Invalid camera frame/);
  assert.equal(FakeSocket.opened.at(-1).closed, true);
});

test("camera telemetry keeps missing age distinct from zero, and routes the chosen rate", () => {
  assert.equal(readCameraAge(null), undefined);
  assert.equal(readCameraAge(" "), undefined);
  assert.equal(readCameraAge("-1"), undefined);
  assert.equal(readCameraAge("0"), 0);
  assert.equal(readCameraAge("0.18"), 0.18);
  assert.equal(formatMilliseconds(undefined), "—");
  assert.equal(formatMilliseconds(180), "180 ms");
  assert.equal(cameraStreamPath("s1u-01", "rlark-robot", "head", 15), "/api/v1/rlinf.io/v1alpha1/nodes/s1u-01/cameras/head/stream?namespace=rlark-robot&fps=15");
});


test("latency maps browser paint to the sampled camera clock and rejects unusable timing", () => {
  const clock = cameraClockSample(100, 140, { received_ms: 100010, sent_ms: 100020 });
  assert.deepEqual(clock, { offsetMs: 99895, uncertaintyMs: 15, sampledAt: 140 });
  assert.deepEqual(cameraDisplayLatency(99995, 175, clock), { elapsedMs: 75, uncertaintyMs: 15, displayAt: 175 });
  assert.equal(cameraDisplayLatency(undefined, 175, clock), undefined);
  assert.equal(cameraDisplayLatency(100200, 175, clock), undefined);
  assert.equal(cameraDisplayLatency(99995, 31000, clock), undefined);
  assert.equal(cameraClockSample(100, 500, { received_ms: 100010, sent_ms: 100020 }), undefined);
});

test("duplicate frames are acknowledged and extend the watchdog without inflating visible FPS", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const frames = cameraFrames("/stream", new AbortController().signal);
  const first = frames.next();
  const socket = FakeSocket.opened.at(-1);
  const send = (body) => socket.onmessage({ data: message(Buffer.from(body)) });
  send("one");
  await first;
  const next = frames.next();
  t.mock.timers.tick(6000);
  send("one");
  await Promise.resolve();
  assert.equal(socket.sent, 2);
  t.mock.timers.tick(4000);
  send("two");
  assert.equal(Buffer.from((await next).value.jpeg).toString(), "two");
  const waiting = frames.next();
  t.mock.timers.tick(8000);
  assert.equal((await waiting).done, true);
  assert.equal(socket.closed, true);
});

test("a preview the Gateway refuses says why, shows a still and connects again; a hidden tab ends it", async () => {
  mock.timers.enable({ apis: ["setTimeout"] });
  const { window, document } = globalThis;
  const seen = [];
  const listeners = new Set();
  globalThis.window = globalThis;
  globalThis.document = {
    hidden: false,
    querySelector: () => null,
    addEventListener: (_, listener) => listeners.add(listener),
    removeEventListener: (_, listener) => listeners.delete(listener),
  };
  const settle = () => new Promise((resolve) => setImmediate(resolve));
  const opened = FakeSocket.opened.length;
  const connections = () => FakeSocket.opened.length - opened;
  const close = openCameraPreview({
    streamPath: "/stream",
    framePath: "/head.jpg",
    load: async (path) => { seen.push(path); return new Response("jpeg", { headers: { "X-Age-Seconds": "0.5" } }); },
    onStill: (url, times) => { seen.push(`still ${times.ageSeconds}`); URL.revokeObjectURL(url); },
    onFrame: (url, times) => { seen.push(`frame ${times.ageSeconds}`); URL.revokeObjectURL(url); },
    onDisconnected: (refusal) => seen.push(`disconnected ${refusal}`),
    onHidden: () => seen.push("hidden"),
  });
  try {
    mock.timers.tick(100);
    FakeSocket.opened.at(-1).onclose({ reason: "stream limit reached" });
    await settle();
    assert.deepEqual(seen, ["disconnected stream limit reached", "/head.jpg", "still 0.5"]);

    mock.timers.tick(5000);
    assert.equal(connections(), 2);
    FakeSocket.opened.at(-1).onmessage({ data: message(Buffer.from("jpeg")) });
    await settle();
    assert.equal(seen.at(-1), "frame 0.18");

    globalThis.document.hidden = true;
    for (const listener of listeners) listener();
    assert.deepEqual(seen.slice(-2), ["disconnected ", "hidden"]);
    mock.timers.tick(60000);
    assert.equal(connections(), 2);

    // Shown again it connects at once, and only once however often the tab says so.
    globalThis.document.hidden = false;
    for (const listener of listeners) { listener(); listener(); }
    assert.equal(connections(), 3);
  } finally {
    close();
    assert.equal(listeners.size, 0);
    Object.assign(globalThis, { window, document });
    mock.timers.reset();
  }
});

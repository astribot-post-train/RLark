import assert from "node:assert/strict";
import test from "node:test";
import { playCamera } from "../dist/test/astribot/lib/cameraPlayer.js";

const PATH = "/rlark/api/v1/rlinf.io/v1alpha1/nodes/s1u-01/cameras/head/video?namespace=site&quality=small";

// The browser's part of a video: ranges are what the element holds, and operations what the buffer was told to do.
function fakeBrowser(t, page) {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const browser = { supported: true, ranges: [], operations: [], sent: 0, frames: new Map(), closed: 0 };
  const buffered = {
    get length() { return browser.ranges.length; },
    start: (index) => browser.ranges[index][0],
    end: (index) => browser.ranges[index][1],
  };
  const buffer = {
    updating: false, buffered,
    appendBuffer(data) { browser.operations.push(data); this.updating = true; },
    remove(from, to) { browser.operations.push(["remove", from, to]); this.updating = true; },
  };
  const video = {
    buffered, currentTime: 0, playbackRate: 1, paused: true, error: null,
    play: async () => { video.paused = false; },
    load() { browser.source.readyState = "closed"; },
    removeAttribute() { video.src = ""; },
    requestVideoFrameCallback(callback) { browser.frames.set(1, callback); return 1; },
    cancelVideoFrameCallback: (id) => browser.frames.delete(id),
  };
  globalThis.window = {};
  globalThis.location = page;
  globalThis.MediaSource = class { static isTypeSupported = () => browser.supported; constructor() { browser.source = this; this.readyState = "closed"; } addSourceBuffer(type) { browser.type = type; return buffer; } };
  globalThis.WebSocket = class { constructor(url) { browser.socket = this; this.url = url; } send(data) { assert.equal(data, ""); browser.sent++; } close() { browser.closed++; } };
  t.mock.method(URL, "createObjectURL", () => "blob:video");
  t.mock.method(URL, "revokeObjectURL", () => {});
  browser.video = video;
  browser.open = () => { browser.source.readyState = "open"; browser.source.onsourceopen(); };
  browser.receive = (data) => browser.socket.onmessage({ data });
  browser.appended = (...ranges) => { browser.ranges = ranges; buffer.updating = false; buffer.onupdateend(); };
  browser.present = () => browser.frames.get(1)();
  return browser;
}

function play(browser) {
  const events = [];
  const stop = playCamera(browser.video, PATH, {
    onPlaying: () => events.push("playing"),
    onWaiting: () => events.push("waiting"),
    onEnd: (code, reason) => events.push([code, reason]),
  });
  return { events, stop };
}

test("a video comes from the relay's port inside the office and from the page's own address outside", (t) => {
  const inside = fakeBrowser(t, { protocol: "http:", host: "10.0.0.5:18081", hostname: "10.0.0.5" });
  play(inside).stop();
  assert.equal(inside.socket.url, `ws://10.0.0.5:8890${PATH}`);
  globalThis.location = { protocol: "https:", host: "example.com:51821", hostname: "example.com" };
  play(inside).stop();
  assert.equal(inside.socket.url, `wss://example.com:51821${PATH}`);
});

test("messages are answered as they come, appended in order, and the picture follows the newest", (t) => {
  const browser = fakeBrowser(t, { protocol: "http:", host: "a", hostname: "a" });
  const { stop } = play(browser);
  browser.receive("header");
  // The source is open before it has told so: there is no buffer yet, and the message is answered all the same.
  browser.source.readyState = "open";
  browser.receive("one");
  assert.deepEqual([browser.sent, browser.operations], [2, []]);
  browser.open();
  assert.equal(browser.source.duration, Infinity);
  assert.deepEqual(browser.operations, ["header"]);
  browser.appended();
  assert.deepEqual(browser.operations, ["header", "one"]);
  // The first frames carry the robot's own time.
  browser.appended([100, 100.1]);
  assert.equal(browser.video.currentTime, 100);
  assert.equal(browser.video.paused, false);
  browser.appended([100, 100.5]);
  assert.deepEqual([browser.video.currentTime, browser.video.playbackRate], [100, 1.1]);
  browser.appended([100, 101]);
  assert.deepEqual([browser.video.currentTime, browser.video.playbackRate], [100.9, 1.1]);
  browser.appended([100, 101]);
  assert.equal(browser.video.playbackRate, 1);
  // Frames the relay dropped leave a gap.
  browser.appended([100, 101], [101.5, 101.52]);
  assert.equal(browser.video.currentTime, 101.5);

  browser.video.currentTime = 111;
  browser.ranges = [[100, 111]];
  browser.receive("two");
  assert.deepEqual(browser.operations.at(-1), ["remove", 0, 106]);
  browser.appended([106, 111]);
  assert.equal(browser.operations.at(-1), "two");
  stop();
  assert.equal(browser.closed, 1);
  // What the browser still has to say after the end is not appended.
  browser.appended();
  assert.equal(browser.operations.at(-1), "two");
});

test("three seconds without a picture are reported, and an end is told once", (t) => {
  const browser = fakeBrowser(t, { protocol: "http:", host: "a", hostname: "a" });
  const { events } = play(browser);
  t.mock.timers.tick(3000);
  browser.present();
  browser.present();
  t.mock.timers.tick(2900);
  browser.present();
  t.mock.timers.tick(2900);
  assert.deepEqual(events, ["waiting", "playing"]);
  t.mock.timers.tick(100);
  browser.present();
  assert.deepEqual(events, ["waiting", "playing", "waiting", "playing"]);
  browser.socket.onclose({ code: 4503, reason: "camera ended" });
  t.mock.timers.tick(10000);
  assert.deepEqual(events.slice(4), [[4503, "camera ended"]]);
  assert.deepEqual([browser.video.src, browser.socket.onclose, browser.frames.size], ["", null, 0]);
  // An end before the source has opened: the browser's late word of it finds nobody.
  assert.equal(browser.source.onsourceopen, null);

  const broken = play(browser);
  browser.video.error = { message: "decode failed" };
  browser.video.onerror();
  assert.deepEqual(broken.events, [[0, "decode failed"]]);
});

test("a browser that cannot play the video is told so, and nothing is opened", (t) => {
  const browser = fakeBrowser(t, { protocol: "http:", host: "a", hostname: "a" });
  browser.supported = false;
  const codec = play(browser);
  browser.supported = true;
  delete browser.video.requestVideoFrameCallback;
  const frameCallback = play(browser);
  delete globalThis.MediaSource;
  const mediaSource = play(browser);
  play(browser).stop();
  const events = [codec.events, frameCallback.events, mediaSource.events];
  assert.deepEqual(events, [[], [], []]); // not before the caller has what stops it
  t.mock.timers.tick(1);
  assert.deepEqual(events, Array(3).fill([[0, "这个浏览器不能播放视频，请升级浏览器"]]));
  assert.equal(browser.socket, undefined);
});

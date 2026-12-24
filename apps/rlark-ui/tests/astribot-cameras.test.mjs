import assert from "node:assert/strict";
import test from "node:test";
import {
  CAMERA_VIEWS,
  cameraAge,
  cameraCells,
  cameraFramePath,
  camerasPath,
  cameraVideoPath,
  guestSnapshotCells,
  publishedCameras,
} from "../dist/test/astribot/lib/cameras.js";

const camera = (fields) => ({
  state: "ok", fps: 30, age_seconds: 0.03, step: 0, attempts: 0, next_attempt_at: null, last_action: null, last_result: null,
  diagnosis: null, usb: null, usb_advice: null, ...fields,
});

test("the wall is head, torso / wrist_left, wrist_right, and a body's missing views say so", () => {
  assert.deepEqual(CAMERA_VIEWS, ["head", "torso", "wrist_left", "wrist_right"]);
  // s1u_observer: head and torso only.
  const cells = cameraCells({ state: "ok", updated_at: 1795000000, cameras: { head: camera(), torso: camera({ age_seconds: 12.4 }) } }, true);
  assert.deepEqual(cells.map((cell) => [cell.view, cell.name, cell.present, cell.badge, cell.age, cell.frames]), [
    ["head", "头部", true, "正常", "0.0 秒前", true],
    ["torso", "躯干", true, "正常", "12 秒前", true],
    ["wrist_left", "左腕", false, "该本体没有这路相机", "—", false],
    ["wrist_right", "右腕", false, "该本体没有这路相机", "—", false],
  ]);
  // Before the robot's first answer nothing is said to be missing.
  assert.ok(cameraCells(undefined, true).every((cell) => cell.present === undefined && cell.badge === "等待相机状态" && !cell.frames));
});

test("each camera's badge follows its state and the step its recovery is at", () => {
  const badge = (fields) => {
    const [cell] = cameraCells({ state: "recovering", updated_at: 0, cameras: { head: camera(fields) } }, true);
    return [cell.badge, cell.tone, cell.frames];
  };
  assert.deepEqual(badge({}), ["正常", "online", true]);
  assert.deepEqual(badge({ state: "slow", fps: 5 }), ["帧率低", "pending", true]);
  assert.deepEqual(badge({ state: "stale", age_seconds: 7 }), ["无画面", "failed", true]);
  assert.deepEqual(badge({ state: "absent", age_seconds: null }), ["无画面", "failed", false]);
  assert.deepEqual(badge({ state: "stale", step: 1, attempts: 2 }), ["恢复中 第 1 步", "pending", true]);
  assert.deepEqual(badge({ state: "absent", step: 2 }), ["恢复中 第 2 步", "pending", false]);
  assert.deepEqual(badge({ state: "stale", step: 3 }), ["需要断电或 USB 复位", "failed", true]);
  // A stuck camera that sends again (it leaves stuck after 5 minutes of frames) is as its frames say.
  assert.deepEqual(badge({ state: "ok", step: 3 }), ["正常", "online", true]);
  // A slow camera's driver restart (step 1) is not a recovery from no frames.
  assert.deepEqual(badge({ state: "slow", step: 1 }), ["帧率低", "pending", true]);
  assert.equal(cameraCells({ state: "ok", updated_at: 0, cameras: { head: camera({ state: "stale", step: 3 }) } }, false)[0].badge,
    "Needs a power cycle or USB reset");
});

test("ages and the Gateway's paths", () => {
  assert.equal(cameraAge(null, true), "—");
  assert.equal(cameraAge(0.123, false), "0.1s ago");
  assert.equal(cameraAge(95.6, true), "1 分钟前");
  assert.equal(camerasPath("s1u-03-x86", "rlark-robot"), "/api/v1/rlinf.io/v1alpha1/nodes/s1u-03-x86/cameras?namespace=rlark-robot");
  assert.equal(cameraFramePath("s1u-03-x86", "rlark-robot", "wrist_left"),
    "/api/v1/rlinf.io/v1alpha1/nodes/s1u-03-x86/cameras/wrist_left.jpg?namespace=rlark-robot");
  // The relay tells whose camera it is by the prefix, whatever address the page came from.
  assert.equal(cameraVideoPath("s1u-03-x86", "rlark-robot", "wall", "small"),
    "/rlark/api/v1/rlinf.io/v1alpha1/nodes/s1u-03-x86/cameras/wall/video?namespace=rlark-robot&quality=small");
});

test("while the live report cannot be read no view shows a state, the published report gives the body's views only", () => {
  const published = publishedCameras(JSON.stringify({ state: "ok", updated_at: 0, cameras: { head: camera(), torso: camera({ state: "stale" }) } }));
  assert.equal(publishedCameras(undefined), undefined);
  assert.equal(publishedCameras("{"), undefined);
  assert.deepEqual(cameraCells(published, true, false).map((cell) => [cell.view, cell.present, cell.badge, cell.tone, cell.age, cell.frames]), [
    ["head", true, "读不到实时状态", "stopped", "—", false],
    ["torso", true, "读不到实时状态", "stopped", "—", false],
    ["wrist_left", false, "该本体没有这路相机", "stopped", "—", false],
    ["wrist_right", false, "该本体没有这路相机", "stopped", "—", false],
  ]);
  assert.ok(cameraCells(undefined, false, false).every((cell) => cell.present === undefined && cell.badge === "Live state unavailable" && !cell.frames));
});

test("a guest card asks for JPEGs when the station list has no camera report, and stays dark otherwise", () => {
  const quiet = guestSnapshotCells(undefined, true, false);
  assert.ok(quiet.every((cell) => !cell.frames && cell.badge === "读不到实时状态" && cell.badge !== "正常"));
  const asking = guestSnapshotCells(undefined, false, true);
  assert.deepEqual(asking.map((cell) => [cell.view, cell.frames, cell.badge]), [
    ["head", true, "Live state unavailable"],
    ["torso", true, "Live state unavailable"],
    ["wrist_left", true, "Live state unavailable"],
    ["wrist_right", true, "Live state unavailable"],
  ]);
  const report = {
    state: "ok", updated_at: 0, cameras: {
      head: camera(),
      torso: camera({ state: "absent", age_seconds: null }),
      wrist_right: camera(),
    },
  };
  const limited = guestSnapshotCells(report, true, true);
  assert.deepEqual(limited.map((cell) => [cell.view, cell.present, cell.frames, cell.badge]), [
    ["head", true, true, "正常"],
    ["torso", true, false, "无画面"],
    ["wrist_left", false, false, "该本体没有这路相机"],
    ["wrist_right", true, true, "正常"],
  ]);
  assert.ok(guestSnapshotCells(report, true, false).every((cell) => !cell.frames));
});

test("a stuck camera says why and what the Orin showed, and a camera's USB advice is said whatever its state", () => {
  const usb = { path: "2-3.3.3", device: 13, speed: 5000, hubs: ["0bda:0420", "0424:5806"] };
  const advice = "与 torso、wrist_left、wrist_right 共用 USB 根口 2-3（经 2 级 hub），建议改接独立根口";
  const [head, torso] = cameraCells({ state: "stuck", updated_at: 0, cameras: {
    head: camera({ state: "stale", step: 3, last_action: "stuck", last_result: "疑似硬件：USB 复位后 52 秒又停，需要断电或现场检查接线",
      diagnosis: "在 USB 2-3.3.3（5000M，经 2 级 hub）；厂商相机进程在跑", usb, usb_advice: advice }),
    torso: camera({ usb: { ...usb, path: "2-3.4.6" } }),
  } }, true);
  assert.equal(head.badge, "复位后又停，疑似相机坏了，请现场检查");
  assert.equal(head.note, "疑似硬件：USB 复位后 52 秒又停，需要断电或现场检查接线；在 USB 2-3.3.3（5000M，经 2 级 hub）；厂商相机进程在跑");
  assert.equal(head.advice, advice);
  assert.equal(torso.note, undefined);
  assert.equal(torso.advice, undefined);
  // Before the Orin answers, the reason alone; once it sends again, neither.
  const [waiting] = cameraCells({ state: "stuck", updated_at: 0, cameras: { head: camera({ state: "absent", step: 3, last_result: "相机需要断电或 USB 复位" }) } }, true);
  assert.equal(waiting.note, "相机需要断电或 USB 复位");
  const [back] = cameraCells({ state: "ok", updated_at: 0, cameras: { head: camera({ step: 3, last_result: "相机需要断电或 USB 复位" }) } }, true);
  assert.equal(back.note, undefined);
});

test("a camera that only hands bring back says which", () => {
  const badges = (last_result) => [true, false].map((zh) =>
    cameraCells({ state: "stuck", updated_at: 0, cameras: { head: camera({ state: "stale", step: 3, last_result }) } }, zh)[0].badge);
  assert.deepEqual(badges("头部相机与 wrist_left 接在同一个 USB 根口（头部 2-1.3.3，wrist_left 2-1.2），头部深度突发挤掉它的帧"),
    ["和头部相机插在同一个 USB 根口，请断电后对调插头", "On the head's USB port: power off and swap the plugs"]);
  assert.deepEqual(badges("相机在 USB 2-3.2.3 有连接但不应答（USB3 链路坏）：先断整机总电再上电"),
    ["有连接但不应答，请断总电重上，再查线和接头", "Connected but silent: cut the main power, then check its cable"]);
});

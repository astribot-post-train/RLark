import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";
import ts from "typescript";
import { ApiError } from "../dist/test/api.js";
import * as controlledRobot from "../dist/test/astribot/lib/controlledRobot.js";
import * as robotPose from "../dist/test/astribot/lib/robotPose.js";
import * as robotHolder from "../dist/test/astribot/lib/robotHolder.js";
import * as robotPowerNote from "../dist/test/astribot/lib/robotPowerNote.js";
import { robotReasonLabel } from "../dist/test/astribot/lib/robotReasons.js";

const { homeBlocked, poseView, robotPoseView } = robotPose;
const NOW = 1_000_000;
const report = (phase, reason = "", at = NOW / 1000 - 1) => ({ phase, reason, at });
const home = (status, reason = "") => ({ action: "home", status, reason, moving: false, at: NOW - 1000 });
const stop = (status, moving) => ({ action: "stop", status, reason: "", moving, at: NOW - 1000 });
const robot = (name, { state = "ready", labels, ...note } = {}) => ({
  key: `robots/${name}`, node: name, namespace: "robots",
  labels: { "rlark.io/power-state": state, ...labels }, powerNote: JSON.stringify(note),
});

const load = (file, modules, globals = {}) => {
  const { outputText } = ts.transpileModule(readFileSync(new URL(`../src/astribot/components/${file}`, import.meta.url), "utf8"), {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  });
  const exports = {};
  runInNewContext(outputText, { exports, AbortController, AbortSignal, ...globals, require(name) {
    if (name.endsWith(".css")) return {};
    assert.ok(name in modules, `Unexpected module ${name}`);
    return modules[name];
  } });
  return exports;
};

// The page's asks without React, and the calls they make.
function loadAsks(globals) {
  const calls = [];
  const asks = load("useRobotPose.ts", {
    react: { useEffect: () => {}, useState: (value) => [value, () => {}], useSyncExternalStore: (_, read) => read() },
    "../../api": { ApiError },
    "../api": { stationsApi: { robotPose: (robots, action, signal) => new Promise((resolve, reject) => {
      const call = { names: robots.map(({ name }) => name), action, signal, reject,
        answer: (status, reason = "") => resolve(robots.map((ref) => ({ ...ref, status, reason }))) };
      signal.addEventListener("abort", () => reject(signal.reason));
      calls.push(call);
    }) } },
    "../lib/robotPose": robotPose,
    "../lib/robotPowerNote": robotPowerNote,
  }, globals);
  return { ...asks, calls, said: (robots) => asks.usePoseViews(robots, false).map((view) => view?.text) };
}

test("what the robot reports is what the page says of it", () => {
  const said = (value, zh = true) => poseView(undefined, value, NOW, zh)?.text;
  assert.equal(said(report("moving")), "移动中");
  assert.equal(said(report("stopping", "stop")), "停止中");
  assert.equal(said(report("arrived")), "已到位");
  assert.equal(said(report("stopped", "control_lost")), "已停止（控制权被拿走）");
  assert.equal(said(report("failed", "not_arrived")), "没到位");
  assert.equal(said(report("failed", "not_stopped")), "停不下来，按急停");
  // Old news is not shown, but for a robot that does not stop.
  assert.equal(said(report("arrived", "", 1)), undefined);
  assert.equal(said(report("failed", "not_stopped", 1)), "停不下来，按急停");
  assert.equal(poseView(undefined, report("failed", "not_stopped"), NOW, true).moving, true);
  assert.equal(said(null), undefined);
});

test("what was asked is said until the robot reports after it", () => {
  const old = report("arrived");
  const asked = (ask, now = old) => poseView({ ...ask, reportedAt: old.at }, now, NOW, false);
  assert.equal(asked(home(0)).text, "Starting…");
  assert.equal(asked(home(202)).text, "Moving");
  assert.equal(asked(home(202), report("arrived", "", old.at + 1)).text, "At home");
  assert.equal(asked(home(409, "in_use")).text, "Not started: in use");
  assert.equal(asked(home(409, "in_use")).moving, false);
  assert.equal(asked({ ...home(409, "in_use"), at: NOW - 600_000 }).text, "At home");  // old news
  // A start without an answer may move; a stop without one needs the emergency stop.
  assert.deepEqual(asked(home(504, "unknown: x")), { text: "Unknown whether it started: it may be moving", tone: "emergency", moving: true });
  assert.deepEqual(asked(stop(502, true)), { text: "Stop unconfirmed: press the emergency stop", tone: "emergency", moving: true });
  // The start's own report coming after the stop was asked confirms nothing.
  assert.equal(asked(stop(502, true), report("moving", "", old.at + 1)).tone, "emergency");
  assert.equal(asked(stop(502, true), report("stopped", "stop", old.at + 1)).text, "Stopped (stop pressed)");
  assert.equal(asked(stop(200, true)).text, "At home");
});

test("a movement nothing is heard of for 30 s is of unknown state", () => {
  const moving = robot("silent", { pose: report("moving") });
  assert.equal(robotPoseView(moving, undefined, NOW, NOW, false).text, "Moving");
  assert.equal(robotPoseView(moving, undefined, NOW, NOW + 30000, false).text, "Moving");
  assert.deepEqual(robotPoseView(moving, undefined, NOW, NOW + 30001, false), { text: "Unknown state: press the emergency stop", tone: "emergency", moving: true });
  assert.equal(robotPoseView(robot("silent", { pose: report("arrived") }), undefined, NOW, NOW + 30002, false).text, "At home");
});

test("the page counts a robot's silence from the last new thing it heard of it", () => {
  const clock = { now: NOW };
  const { said } = loadAsks({ Date: { now: () => clock.now } });
  const moving = (at) => [robot("silent", { pose: report("moving", "", at) })];
  const after = (ms, robots) => { clock.now = NOW + ms; return said(robots)[0]; };
  assert.equal(after(0, moving(1)), "Moving");
  assert.equal(after(30000, moving(1)), "Moving");
  assert.equal(after(30001, moving(1)), "Unknown state: press the emergency stop");
  assert.equal(after(30002, moving(2)), "Moving");
  assert.equal(after(60002, moving(2)), "Moving");
  assert.equal(after(60003, moving(2)), "Unknown state: press the emergency stop");
});

test("a reason is said in words, a self-collision with what to do about it", () => {
  assert.equal(robotReasonLabel("maintenance: host: reboot", false), "under maintenance (host: reboot)");
  assert.equal(robotReasonLabel("something new", false), "something new");
  assert.equal(robotReasonLabel("fault: 16200000", true), "硬件报错（16200000）：会自碰，先把手臂拖开");
  assert.equal(homeBlocked(robot("a", { state: "fault", errors: ["16200000"] }), undefined, true), "硬件报错（16200000）：会自碰，先把手臂拖开");
  assert.equal(homeBlocked(robot("a", { state: "off" }), undefined, false), "Power it on first");
  // RLark is bound by no Run (user 12-08): a robot a Run holds is homed all the same, the Run interrupted.
  assert.equal(homeBlocked(robot("a", { labels: { "rlark.io/robot-claim": "run" } }), undefined, false), "");
  assert.equal(homeBlocked(robot("a"), { text: "Moving", tone: "moving", moving: true }, false), "Moving");
  assert.equal(homeBlocked(robot("a"), undefined, false), "");
});

test("a stop gives up the home requests on their way first and is one request of its own for all", async () => {
  const { askHome, askStop, calls, said } = loadAsks();
  const robots = Array.from({ length: 128 }, (_, index) => robot(`r${index}`));
  const others = [robot("other")];
  const homes = [askHome(robots), askHome(others)];
  assert.deepEqual(calls.map(({ action, names }) => [action, names.length]), [["home", 128], ["home", 1]]);
  const stopping = askStop(robots);
  assert.equal(calls[0].signal.aborted, true);
  assert.equal(calls[1].signal.aborted, false);
  assert.equal(calls[2].action, "stop");
  assert.equal(calls[2].names.length, 128);
  await homes[0];
  // The given-up home's end does not stand over the stop.
  assert.equal(said(robots)[7], "Stopping…");
  calls[2].answer(200);
  await stopping;
  assert.equal(said(robots)[7], undefined);
  calls[1].answer(202);
  await homes[1];
  assert.equal(said(others)[0], "Moving");
});

test("a robot whose home was given up for another one's stop may be moving", async () => {
  const { askHome, askStop, calls, said } = loadAsks();
  const pair = [robot("a"), robot("b")];
  const asked = askHome(pair);
  const stopping = askStop([pair[0]]);
  await asked;
  calls[1].reject(new TypeError("Failed to fetch"));
  await stopping;
  assert.deepEqual(said(pair), ["Stop unconfirmed: press the emergency stop", "Unknown whether it started: it may be moving"]);
});

test("a report that came while the list was read is none of the start that followed it", async () => {
  const { askHome, calls, said } = loadAsks();
  const now = robot("b", { pose: report("stopped", "service_restarted", Date.now() / 1000) });
  said([now]);  // what the page shows by the time the list is confirmed
  const asked = askHome([robot("b", { pose: report("arrived", "", Date.now() / 1000 - 5) })]);
  calls[0].answer(504);
  await asked;
  assert.deepEqual(said([now]), ["Unknown whether it started: it may be moving"]);
});

test("a home the Gateway refuses as a whole started nothing", async () => {
  const { askHome, calls, said } = loadAsks();
  const asked = askHome([robot("a")]);
  calls[0].reject(new ApiError(403, "not an operator"));
  await asked;
  assert.deepEqual(said([robot("a")]), ["Not started: not an operator"]);
});

// The buttons as element trees.
function loadControls(answer = true, views = () => undefined) {
  const sent = [], questions = [];
  const element = (type, props) => ({ type, props });
  const controls = load("RobotControls.tsx", {
    "react/jsx-runtime": { jsx: element, jsxs: element, Fragment: "fragment" },
    "react-dom": {},
    "lucide-react": { House: "house", OctagonX: "octagon", Power: "power" },
    "../../utils/nodes": {},
    "../i18n": { bilingual: (zh) => (zhText, enText) => (zh ? zhText : enText) },
    "../lib/controlledRobot": controlledRobot,
    "../lib/robotPose": robotPose,
    "../lib/robotHolder": robotHolder,
    "./ConfirmDialog": { confirmInPage: async (...question) => { questions.push(question); await undefined; return answer; } },
    "./useRobotPose": { askHome: async (robots) => sent.push(["home", ...robots.map(({ node }) => node)]), askStop: async (robots) => sent.push(["stop", ...robots.map(({ node }) => node)]),
      usePoseViews: (robots) => robots.map(views) },
    "./useRobotPower": {},
  });
  return { ...controls, sent, questions };
}
const turn = () => new Promise((resolve) => setImmediate(resolve));

test("home of one robot goes out on the press; several are listed once, frozen, with the focus on cancel", async () => {
  const one = loadControls();
  one.RobotPoseButton({ robots: [robot("a")], zh: true }).props.onClick();
  assert.deepEqual(one.sent, [["home", "a"]]);
  assert.equal(one.questions.length, 0);

  const several = loadControls();
  const robots = [robot("a"), robot("b", { state: "off" }), robot("c")];
  several.RobotPoseButton({ robots, zh: true }).props.onClick();
  robots[1] = robot("b");
  robots.push(robot("d"));
  await turn();
  assert.deepEqual(several.sent, [["home", "a", "c"]]);
  const [[text, yes, , focusCancel]] = several.questions;
  assert.equal(yes, "回位：2 台");
  assert.match(text, /会动：a、c\n不能动：b（电源未上电，先上电）\n.*关掉页面也会走完.*手放在急停上/);
  assert.equal(focusCancel, true);

  const cancelled = loadControls(false);
  cancelled.RobotPoseButton({ robots: [robot("a"), robot("c")], zh: true }).props.onClick();
  await turn();
  assert.deepEqual(cancelled.sent, []);
});

test("stop is for every robot, asks nothing, is red while one may move and names the emergencies", () => {
  const emergency = { text: "Stop unconfirmed: press the emergency stop", tone: "emergency", moving: true };
  const { RobotStopButton, sent, questions } = loadControls(true, ({ node }) => node === "b" ? emergency : undefined);
  const [button, alert] = RobotStopButton({ robots: [robot("a", { state: "off" }), robot("b")], zh: false, all: true }).props.children;
  button.props.onClick();
  assert.deepEqual(sent, [["stop", "a", "b"]]);
  assert.equal(questions.length, 0);
  assert.match(button.props.className, /is-moving/);
  assert.equal(alert.props.children, "b: Stop unconfirmed: press the emergency stop");
});

test("a robot wanted home says where it is and why not home; any press value is home", () => {
  const { desiredPoseView, robotPoseDesired } = robotPose;
  const labels = (state) => ({ "rlark.io/robot-pose": "home.1796300000", "rlark.io/pose-state": state });
  assert.equal(robotPoseDesired({ "rlark.io/robot-pose": "home.1796300000" }), "home");
  assert.equal(robotPoseDesired({ "rlark.io/robot-pose": "home" }), "home");
  assert.equal(desiredPoseView({}, undefined, true), undefined);
  assert.equal(desiredPoseView(labels("home"), undefined, true).home, true);
  const power = (why) => JSON.stringify({ pose_waiting: why });
  assert.equal(desiredPoseView(labels("waiting"), power("driver_not_running"), true).text, "未回位：驱动没在跑；条件满足后自动回位");
  assert.equal(desiredPoseView(labels("released"), power("control_source: VR"), true).text, "已退出期望回位：控制权在别处（VR）。再点“期望回位”恢复");
  assert.equal(desiredPoseView(labels("released"), power("claimed"), true).text, "Run 占用中，已退出期望回位；再点“期望回位”会打断 Run 回位一次");
  assert.equal(desiredPoseView(labels(""), undefined, true).short, "等待上报");
});

test("a hold-to-move that ended is said in words", () => {
  const report = { phase: "stopped", reason: "operator_hold_expired", at: 100 };
  assert.equal(poseView(undefined, report, 101_000, true).text, "已停止（按住移动已结束）");
  assert.equal(poseView(undefined, report, 101_000, false).text, "Stopped (the operator's hold-to-move ended)");
});

test("a joint limit is said whole in Chinese, with nothing of the vendor's English after it", () => {
  assert.equal(robotReasonLabel("fault: 13231013,13240004", true), "硬件报错（13231013 左臂 1 号关节超限、13240004 右臂 0 号关节超限）");
  assert.equal(robotReasonLabel("fault: 13220001,13210004", true), "硬件报错（13220001 躯干 0 号关节超限、13210004 头部 0 号关节超限）");
  assert.equal(robotReasonLabel("fault: 13231013", false), "hardware error (13231013 Left arm joint 1 torque exceeds limit)");
});

test("a hardware fault's vendor codes are said in words", () => {
  assert.equal(robotReasonLabel("fault: 12244050,12230800", true), "硬件报错（12244050 5 号电机欠压、12230800 EtherCAT 3 号板 CAN8 故障）");
  assert.equal(robotPowerNote.robotPowerCodes(JSON.stringify({ errors: [], waiting: "driver_on asked for; again 80 s after it if it does not take; last error codes 12244180" })), "12244180");
});

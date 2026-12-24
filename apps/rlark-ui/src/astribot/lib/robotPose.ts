import { bilingual, type ZhEn } from "../i18n.js";
import type { ControlledRobot } from "./controlledRobot.js";
import { robotPowerState } from "./robotPower.js";
import { robotPowerNote, type RobotPoseReport } from "./robotPowerNote.js";
import { parenthesized, robotReasonLabel } from "./robotReasons.js";

// What this page asked of a robot last. status is the Gateway's for the robot, 0 while it has not answered; reportedAt is
// the robot's report at the time, so that a later one is known by being another one (no clocks are compared).
export interface PoseAsk {
  action: "home" | "stop";
  status: number;
  reason: string;
  reportedAt?: number;
  // Whether the robot may have been moving when it was asked.
  moving: boolean;
  // When it was asked.
  at: number;
}

// What the page says of a robot's home movement. moving: it moves or may; emergency: somebody must press its stop.
export interface PoseView {
  text: string;
  tone: "moving" | "done" | "alert" | "emergency";
  moving: boolean;
}

// The device reports "moving" once, at the press: it may then wait 15 s for a Run's session to end and 1 s for the
// control, and move for 10 s (astribot/s1u/device/pose.py), before it reports again.
const STALE_MS = 30000;
const REPORT_SHOWN_SECONDS = 600;

const texts = {
  moving: ["移动中", "Moving"],
  stopping: ["停止中", "Stopping"],
  arrived: ["已到位", "At home"],
  stopped: ["已停止", "Stopped"],
  starting: ["起动中…", "Starting…"],
  startUnknown: ["起动结果不明，可能在动", "Unknown whether it started: it may be moving"],
  notStarted: ["没有起动：", "Not started: "],
  stopPending: ["停止中…", "Stopping…"],
  stopUnconfirmed: ["停止未确认，按急停", "Stop unconfirmed: press the emergency stop"],
  stateUnknown: ["状态不明，按急停", "Unknown state: press the emergency stop"],
} satisfies Record<string, ZhEn>;
const text = (key: keyof typeof texts, zh: boolean) => bilingual(zh)(...texts[key]);

// Why home cannot be pressed, by power state; any other state has not been reported.
const homeBlockedTexts: Record<string, ZhEn> = {
  off: ["电源未上电，先上电", "Power it on first"],
  powered: ["驱动没在跑，先启动驱动", "Start the driver first"],
  estop: ["急停已按下", "The emergency stop is pressed"],
  unknown: ["读不到电源状态，厂商监控没有应答", "The power state is unreadable; the vendor's monitor does not answer"],
  unreported: ["电源状态未上报", "The power state has not been reported"],
};

const inMotion = (report: RobotPoseReport) =>
  report.phase === "moving" || report.phase === "stopping";

function reportView(report: RobotPoseReport, zh: boolean): PoseView {
  const reason = robotReasonLabel(report.reason, zh);
  switch (report.phase) {
    case "moving":
    case "stopping":
      return { text: text(report.phase, zh), tone: "moving", moving: true };
    case "arrived":
      return { text: text("arrived", zh), tone: "done", moving: false };
    case "stopped":
      return { text: text("stopped", zh) + parenthesized(reason, zh), tone: "done", moving: false };
    default:
      return report.reason === "not_stopped"
        ? { text: reason, tone: "emergency", moving: true }
        : { text: reason, tone: "alert", moving: false };
  }
}

// A movement and a robot that does not stop are said as long as they are reported (it lies still, or its driver is
// gone); any other report is news for ten minutes.
const isNews = (report: RobotPoseReport, now: number) =>
  inMotion(report) || report.reason === "not_stopped" || now / 1000 - report.at < REPORT_SHOWN_SECONDS;

// A home the robot has not reported on since it was asked. told, its last report, stands over a refusal while the robot
// moves and once the refusal is old.
function homeAskView(
  ask: PoseAsk,
  told: PoseView | undefined,
  now: number,
  zh: boolean,
): PoseView | undefined {
  switch (ask.status) {
    case 0:
      return { text: text("starting", zh), tone: "moving", moving: true };
    case 202:
      return { text: text("moving", zh), tone: "moving", moving: true };
    case 504:
      return { text: text("startUnknown", zh), tone: "emergency", moving: true };
  }
  if (told?.moving || now - ask.at >= REPORT_SHOWN_SECONDS * 1000) return told;
  return { text: text("notStarted", zh) + robotReasonLabel(ask.reason, zh), tone: "alert", moving: false };
}

// What the page says of a robot, from what it asked last and the robot's own report; undefined when there is nothing to
// say.
export function poseView(
  ask: PoseAsk | undefined,
  report: RobotPoseReport | null | undefined,
  now: number,
  zh: boolean,
): PoseView | undefined {
  const told = report && isNews(report, now) ? reportView(report, zh) : undefined;
  const reportedSince = Boolean(report) && report?.at !== ask?.reportedAt;
  if (ask?.action === "home" && !reportedSince) return homeAskView(ask, told, now, zh);
  // The start's own report coming after the stop was asked confirms nothing.
  const stopConfirmed = ask?.status === 200 || (report && reportedSince && !inMotion(report));
  if (ask?.action === "stop" && !stopConfirmed)
    return ask.status === 0
      ? { text: text("stopPending", zh), tone: "moving", moving: ask.moving }
      : { text: text("stopUnconfirmed", zh), tone: "emergency", moving: ask.moving };
  return told;
}

// What is known of a robot's movement, as one mark: while it stays the same nothing new was heard of the robot.
export function poseMark(robot: ControlledRobot, ask: PoseAsk | undefined): string {
  const report = robotPowerNote(robot.powerNote).pose;
  return [ask?.action, ask?.status, report?.phase, report?.at].join();
}

// poseView of a robot whose poseMark has been the same since heardAt, saying so when it has been moving for longer than
// a movement takes without another word of it.
export function robotPoseView(
  robot: ControlledRobot,
  ask: PoseAsk | undefined,
  heardAt: number,
  now: number,
  zh: boolean,
): PoseView | undefined {
  const view = poseView(ask, robotPowerNote(robot.powerNote).pose, now, zh);
  return view?.tone === "moving" && now - heardAt > STALE_MS
    ? { text: text("stateUnknown", zh), tone: "emergency", moving: true }
    : view;
}

// Why home cannot be pressed for a robot, as far as the page knows; "" when it can. The robot decides.
export function homeBlocked(
  robot: ControlledRobot,
  view: PoseView | undefined,
  zh: boolean,
): string {
  const state = robotPowerState(robot.labels);
  if (view?.moving) return view.text;
  if (state === "ready") return "";
  if (state === "fault") return robotReasonLabel(`fault: ${robotPowerNote(robot.powerNote).errors?.join(",") ?? ""}`, zh);
  return bilingual(zh)(...(homeBlockedTexts[state] ?? homeBlockedTexts.unreported));
}

// The desired pose on a robot Node: "home" for rlark.io/robot-pose "home.<when>" (each press a new value), "" for any.
export function robotPoseDesired(labels?: Record<string, string>): "" | "home" {
  return labels?.["rlark.io/robot-pose"]?.split(".")[0] === "home"
    ? "home"
    : "";
}

export interface DesiredPoseView {
  short: string;
  text: string;
  home: boolean;
}

type DesiredPosePair = { short: ZhEn; text: ZhEn };
const desiredPosePairs = {
  home: { short: ["已回位", "Home"], text: ["已回位", "At home"] },
  moving: { short: ["回位中", "Homing"], text: ["正在回位", "Moving home"] },
  unreported: {
    short: ["等待上报", "No report"],
    text: ["期望回位，机器人还没上报回位状态", "Wanted home; the robot has not reported its pose yet"],
  },
  taken: {
    short: ["Run 占用中", "Run has it"],
    text: [
      "Run 占用中，已退出期望回位；再点“期望回位”会打断 Run 回位一次",
      "A Run has the robot and it left its desired home; press Want home again to interrupt the Run and home it once",
    ],
  },
} satisfies Record<string, DesiredPosePair>;

// The words for a robot wanted home by its rlark.io/pose-state; waiting is why it is not there.
function desiredPosePair(state: string, waiting: string): DesiredPosePair {
  const [zhWhy, enWhy] = [robotReasonLabel(waiting, true), robotReasonLabel(waiting, false)];
  switch (state) {
    case "home":
    case "moving":
      return desiredPosePairs[state];
    case "waiting":
      return {
        short: ["未回位", "Not home"],
        text: [`未回位：${zhWhy}；条件满足后自动回位`, `Not home: ${enWhy}; it homes once it may`],
      };
    case "away":
      return {
        short: ["未回位", "Not home"],
        text: [`回位没到位：${zhWhy}；30 秒后自动重试`, `Did not get home: ${enWhy}; tried again in 30 s`],
      };
    case "released":
      if (waiting === "claimed" || waiting === "in_use") return desiredPosePairs.taken;
      return {
        short: ["已退出期望", "Left"],
        text: [
          `已退出期望回位：${zhWhy}。再点“期望回位”恢复`,
          `Left its desired home: ${enWhy}. Press Want home again to resume`,
        ],
      };
    default:
      return desiredPosePairs.unreported;
  }
}

// Where a robot wanted home is (rlark.io/pose-state) and why it is not there (rlark.io/power's pose_waiting); undefined
// when it is not wanted home. short is the button's word, text the whole line.
export function desiredPoseView(
  labels: Record<string, string> | undefined,
  power: string | undefined,
  zh: boolean,
): DesiredPoseView | undefined {
  if (!robotPoseDesired(labels)) return undefined;
  const state = labels?.["rlark.io/pose-state"] ?? "";
  const pair = desiredPosePair(state, robotPowerNote(power).pose_waiting ?? "");
  const t = bilingual(zh);
  return { short: t(...pair.short), text: t(...pair.text), home: state === "home" };
}

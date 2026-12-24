import { bilingual, type ZhEn } from "../i18n.js";
import { vendorHolds } from "./robotHolder.js";

// A robot's desired power is kept on its Node: the label rlark.io/robot-power (off | powered | ready, with the time it
// was set; without it a robot is wanted ready), which this page sets through the Gateway (PUT …/robots/power,
// which records who did) and the robot's model Addon (s1u-robot) converges on all the time.
// What the robot is now is the label rlark.io/power-state the Addon reports.
export type RobotPowerDesired = "off" | "powered" | "ready";
export type RobotPowerState = RobotPowerDesired | "estop" | "fault" | "unknown";
export type RobotPowerAction =
  "power_on" | "driver_on" | "driver_off" | "power_off";

// Ends the power question of the console and the command question of the operator page.
export const robotSafetyCheck: ZhEn = [
  "请确认这些机器人周围安全、现场有人守着急停。",
  "Make sure the robots' surroundings are safe and someone is at their emergency stops.",
];

export function robotPowerState(
  labels?: Record<string, string>,
): RobotPowerState | "" {
  return (
    (labels?.["rlark.io/power-state"] as RobotPowerState | undefined) ?? ""
  );
}

// The desired state in force, as the Addon reports it (rlark.io/power-desired: the label's state, or ready since a Run
// used the robot); a robot whose Addon has not reported yet is wanted ready.
export function robotPowerDesired(
  labels?: Record<string, string>,
): RobotPowerDesired {
  const value = labels?.["rlark.io/power-desired"];
  return value === "off" || value === "powered" ? value : "ready";
}

// A robot by its labels, as the Gateway counts them: whoever holds it.
export const isRobot = (labels?: Record<string, string>) =>
  Boolean(labels?.["rlark.io/robot-model"]) || labels?.["rlark.io/node-category"] === "robot";

// A robot RLark commands: it carries a robot model (its desired power can be set whether or not its model Addon
// reports the power yet), and its vendor does not hold it.
export const isRobotNode = (labels?: Record<string, string>) =>
  Boolean(labels?.["rlark.io/robot-model"]) && !vendorHolds(labels);

interface PowerStateView {
  label: ZhEn;
  // Two or three words for dense surfaces: station cards and the fleet table.
  short: ZhEn;
  statusClass: string;
}

const powerStates: Record<RobotPowerState, PowerStateView> = {
  off: { label: ["未上电", "Off"], short: ["未上电", "Off"], statusClass: "status-offline" },
  powered: {
    label: ["已上电，驱动未启动", "Powered, driver stopped"],
    short: ["已上电", "Powered"],
    statusClass: "status-pending",
  },
  ready: {
    label: ["已上电，驱动在跑", "Powered, driver running"],
    short: ["运行中", "Running"],
    statusClass: "status-online",
  },
  estop: { label: ["急停已按下", "Emergency stop pressed"], short: ["急停", "E-stop"], statusClass: "status-error" },
  fault: { label: ["硬件报错", "Hardware error"], short: ["硬件报错", "Hardware error"], statusClass: "status-error" },
  unknown: {
    label: ["读不到（厂商监控没有应答）", "Unknown (the vendor's monitor does not answer)"],
    short: ["读不到", "Unreadable"],
    statusClass: "status-pending",
  },
};

export function robotPowerStateLabel(state: RobotPowerState, zh: boolean): string {
  return bilingual(zh)(...powerStates[state].label);
}

export function robotPowerShortLabel(state: RobotPowerState | "", zh: boolean): string {
  return state && bilingual(zh)(...powerStates[state].short);
}

export function robotPowerStateClass(state: RobotPowerState): string {
  return powerStates[state].statusClass;
}

export interface RobotPowerActionItem {
  action: RobotPowerAction;
  group: "power" | "driver";
  zh: string;
  en: string;
}

export const robotPowerActions: readonly RobotPowerActionItem[] = [
  { action: "power_on", group: "power", zh: "上电", en: "Power on" },
  { action: "power_off", group: "power", zh: "下电", en: "Power off" },
  { action: "driver_on", group: "driver", zh: "启动驱动", en: "Start driver" },
  { action: "driver_off", group: "driver", zh: "关闭驱动", en: "Stop driver" },
];

// What each of the page's four buttons makes the desired state: powering on leaves a driver that is wanted running
// wanted, stopping the driver leaves the motors on.
export function robotPowerAfter(
  action: RobotPowerAction,
  desired: RobotPowerDesired,
): RobotPowerDesired {
  return (
    {
      power_on: desired === "off" ? "powered" : desired,
      driver_on: "ready",
      driver_off: desired === "off" ? "off" : "powered",
      power_off: "off",
    } as const
  )[action];
}

// What a power state keeps from being used, in the words of each place that says so.
interface PowerLimits {
  // Every power and driver action without an answer of its own in powerActionBlocks.
  action?: ZhEn;
  // The home button; with a hardware error the robot's codes say it (homeBlocked, lib/robotPose.ts).
  home?: ZhEn;
  // The line under a tile's controls.
  note?: ZhEn;
}

const powerLimits: Record<RobotPowerState | "", PowerLimits> = {
  off: {
    home: ["电源未上电，先上电", "Power it on first"],
    note: ["未上电：启动驱动与回位需先上电", "Power is off: start the driver and home need power first"],
  },
  powered: { home: ["驱动没在跑，先启动驱动", "Start the driver first"] },
  ready: {},
  estop: {
    action: ["急停已按下，先解除急停", "The emergency stop is pressed; release it first"],
    home: ["急停已按下", "The emergency stop is pressed"],
    note: [
      "急停已按下：上电与启动驱动不可用，下电仍可下发",
      "Emergency stop pressed: power-on and start-driver are unavailable; power-off can still be sent",
    ],
  },
  fault: {
    action: ["电源状态为硬件报错", "The power reports a hardware error"],
    note: [
      "硬件报错：上电与启动驱动不可用，下电仍可下发",
      "Hardware error: power-on and start-driver are unavailable; power-off can still be sent",
    ],
  },
  unknown: {
    action: ["读不到电源状态，电源服务会拒绝", "The power state is unreadable; the power service will refuse"],
    home: ["读不到电源状态，厂商监控没有应答", "The power state is unreadable; the vendor's monitor does not answer"],
    note: ["读不到电源状态：操作可能被电源服务拒绝", "The power state is unreadable: the power service may refuse the command"],
  },
  "": {
    action: ["电源状态未上报", "The power state has not been reported"],
    home: ["电源状态未上报", "The power state has not been reported"],
    note: ["电源状态未上报：驱动操作暂不可用", "The power state has not been reported: driver controls wait for it"],
  },
};

function powerLimit(state: RobotPowerState | "", place: keyof PowerLimits, zh: boolean): string {
  const said = powerLimits[state][place];
  return said ? bilingual(zh)(...said) : "";
}

// Per action, the states with their own answer: what is in the way, or null where the action can be used.
const powerActionBlocks: Record<RobotPowerAction, Partial<Record<RobotPowerState | "", ZhEn | null>>> = {
  power_on: {
    powered: ["已上电", "Already powered"],
    ready: ["已上电，驱动在跑", "Powered; the driver is running"],
    off: null,
    "": null,
  },
  power_off: { off: ["已下电", "Already off"], powered: null, ready: null, estop: null, fault: null, "": null },
  driver_on: {
    off: ["先上电", "Power it on first"],
    ready: ["驱动已在跑", "The driver is already running"],
    powered: null,
  },
  driver_off: {
    off: ["未上电", "Power is off"],
    powered: ["驱动已停", "The driver is already stopped"],
    ready: null,
  },
};

// Why a power or driver button cannot be used from the state the robot reports now: "" when it can. The robot's
// power service still has the final say; this only keeps a control that cannot act on the current state from
// looking available, and says what is in the way.
export function robotPowerActionBlocked(action: RobotPowerAction, state: RobotPowerState | "", zh: boolean): string {
  const own = powerActionBlocks[action][state];
  if (own === undefined) return powerLimit(state, "action", zh);
  return own ? bilingual(zh)(...own) : "";
}

// Why the power state keeps a robot from being sent home: "" when it does not.
export const robotPowerHomeBlocked = (state: RobotPowerState | "", zh: boolean) => powerLimit(state, "home", zh);

const powerActionTimings: Record<RobotPowerAction, ZhEn> = {
  power_on: ["上电约十几秒", "power-on takes seconds to tens of seconds"],
  power_off: ["下电约十几秒", "power-off takes seconds to tens of seconds"],
  driver_on: ["驱动启动约几秒", "the driver starts in a few seconds"],
  driver_off: ["驱动关闭约几秒", "the driver stops in a few seconds"],
};

// Roughly how long the device takes for this action: a hint for the accepted-but-not-observed state, not a timeout.
export function robotPowerActionTiming(action: RobotPowerAction, zh: boolean): string {
  return bilingual(zh)(...powerActionTimings[action]);
}

// The long-form caveat shown in a tooltip: powering on again waits about ten seconds after a power-off.
export function robotPowerActionWait(
  action: RobotPowerAction,
  zh: boolean,
): string {
  const timing = robotPowerActionTiming(action, zh);
  if (action !== "power_on") return timing;
  return bilingual(zh)(
    `${timing}；刚下电后约 10 秒内不能再上电`,
    `${timing}; after a power-off, powering on waits about 10 s`,
  );
}

// The visible line under a tile's controls: what in the current state makes one of them unavailable. Empty while
// the robot reports a state in which the relevant control can act.
export const robotPowerStateNote = (state: RobotPowerState | "", zh: boolean) => powerLimit(state, "note", zh);

import type { CRDNode } from "../../types.js";
import { parseAnnotation } from "./annotation.js";

// A robot's desired power is kept on its Node: the label rlark.io/robot-power (off | powered | ready, with the time it
// was set; without it a robot is wanted ready), which this page sets through the Gateway (PUT …/robots/power,
// which records who did) and the robot's model Addon (s1u-robot) converges on all the time.
// What the robot is now is the label rlark.io/power-state the Addon reports.
export type RobotPowerDesired = "off" | "powered" | "ready";
export type RobotPowerState = RobotPowerDesired | "estop" | "fault" | "unknown";
export type RobotPowerAction =
  "power_on" | "driver_on" | "driver_off" | "power_off";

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

// A node is a robot when it carries a robot model: its desired power can be set whether or not its model Addon
// reports the power yet (one that has not started).
// One its vendor holds is not RLark's to command.
export function isRobotNode(labels?: Record<string, string>): boolean {
  return (
    !!labels?.["rlark.io/robot-model"] &&
    labels["rlark.io/robot-holder"] !== "vendor"
  );
}

const powerStates: Record<RobotPowerState, [string, string]> = {
  off: ["未上电", "Off"],
  powered: ["已上电，驱动未启动", "Powered, driver stopped"],
  ready: ["已上电，驱动在跑", "Powered, driver running"],
  estop: ["急停已按下", "Emergency stop pressed"],
  fault: ["硬件报错", "Hardware error"],
  unknown: ["读不到（厂商监控没有应答）", "Unknown (the vendor's monitor does not answer)"],
};

export function robotPowerStateLabel(state: RobotPowerState, zh: boolean): string {
  return powerStates[state][zh ? 0 : 1];
}

// Short 2-3 word power-state labels for dense surfaces (station cards and fleet table).
export const robotPowerShortLabels: Record<RobotPowerState, readonly [string, string]> = {
  ready: ["运行中", "Running"],
  powered: ["已上电", "Powered"],
  off: ["未上电", "Off"],
  estop: ["急停", "E-stop"],
  fault: ["硬件报错", "Hardware error"],
  unknown: ["读不到", "Unreadable"],
};

export function robotPowerShortLabel(state: RobotPowerState | "", zh: boolean): string {
  return state ? robotPowerShortLabels[state][zh ? 0 : 1] : "";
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

export function robotPowerStateClass(state: RobotPowerState): string {
  return (
    {
      off: "status-offline",
      powered: "status-pending",
      ready: "status-online",
      estop: "status-error",
      fault: "status-error",
      unknown: "status-pending",
    } as const
  )[state];
}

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

type Said = [zh: string, en: string];
// What keeps every action but power-off from acting in an alarm state, and the driver actions before power is reported.
const powerAlerts: Record<string, Said> = {
  estop: ["急停已按下，先解除急停", "The emergency stop is pressed; release it first"],
  fault: ["电源状态为硬件报错", "The power reports a hardware error"],
  unknown: ["读不到电源状态，电源服务会拒绝", "The power state is unreadable; the power service will refuse"],
  "": ["电源状态未上报", "The power state has not been reported"],
};
// Per action, the states with their own answer: what is in the way, or null where the action can be used.
const powerActionBlocks: Record<RobotPowerAction, Record<string, Said | null>> = {
  power_on: { powered: ["已上电", "Already powered"], ready: ["已上电，驱动在跑", "Powered; the driver is running"], off: null, "": null },
  power_off: { off: ["已下电", "Already off"], powered: null, ready: null, estop: null, fault: null, "": null },
  driver_on: { off: ["先上电", "Power it on first"], ready: ["驱动已在跑", "The driver is already running"], powered: null },
  driver_off: { off: ["未上电", "Power is off"], powered: ["驱动已停", "The driver is already stopped"], ready: null },
};

// Why a power or driver button cannot be used from the state the robot reports now: "" when it can. The robot's
// power service still has the final say; this only keeps a control that cannot act on the current state from
// looking available, and says what is in the way.
export function robotPowerActionBlocked(action: RobotPowerAction, state: RobotPowerState | "", zh: boolean): string {
  const own = powerActionBlocks[action][state];
  const said = own === undefined ? powerAlerts[state] : own;
  return said ? said[zh ? 0 : 1] : "";
}

const powerActionTimings: Record<RobotPowerAction, Said> = {
  power_on: ["上电约十几秒", "power-on takes seconds to tens of seconds"],
  power_off: ["下电约十几秒", "power-off takes seconds to tens of seconds"],
  driver_on: ["驱动启动约几秒", "the driver starts in a few seconds"],
  driver_off: ["驱动关闭约几秒", "the driver stops in a few seconds"],
};

// Roughly how long the device takes for this action: a hint for the accepted-but-not-observed state, not a timeout.
export function robotPowerActionTiming(action: RobotPowerAction, zh: boolean): string {
  return powerActionTimings[action][zh ? 0 : 1];
}

// The long-form caveat shown in a tooltip: powering on again waits about ten seconds after a power-off.
export function robotPowerActionWait(
  action: RobotPowerAction,
  zh: boolean,
): string {
  const timing = robotPowerActionTiming(action, zh);
  return action === "power_on"
    ? zh
      ? `${timing}；刚下电后约 10 秒内不能再上电`
      : `${timing}; after a power-off, powering on waits about 10 s`
    : timing;
}

const powerStateNotes: Record<string, [string, string]> = {
  off: ["未上电：启动驱动与回位需先上电", "Power is off: start the driver and home need power first"],
  estop: [
    "急停已按下：上电与启动驱动不可用，下电仍可下发",
    "Emergency stop pressed: power-on and start-driver are unavailable; power-off can still be sent",
  ],
  fault: [
    "硬件报错：上电与启动驱动不可用，下电仍可下发",
    "Hardware error: power-on and start-driver are unavailable; power-off can still be sent",
  ],
  unknown: ["读不到电源状态：操作可能被电源服务拒绝", "The power state is unreadable: the power service may refuse the command"],
  "": ["电源状态未上报：驱动操作暂不可用", "The power state has not been reported: driver controls wait for it"],
};

// The visible line under a tile's controls: what in the current state makes one of them unavailable. Empty while
// the robot reports a state in which the relevant control can act.
export function robotPowerStateNote(state: RobotPowerState | "", zh: boolean): string {
  return powerStateNotes[state]?.[zh ? 0 : 1] ?? "";
}

// The last home movement as the robot's power service reports it; at is when the phase began, by the robot's clock.
export interface RobotPoseReport {
  phase: "moving" | "stopping" | "arrived" | "stopped" | "failed";
  reason: string;
  at: number;
}

// The power service's annotation rlark.io/power. waiting: why the robot is not converging on the desired state now (in
// use, the 10-second wait after a power-off, a pressed emergency stop, the vendor's service). errors: the vendor's codes.
export function robotPowerNote(annotation?: string): {
  waiting?: string;
  errors?: string[];
  // Why a robot wanted home is not moving there.
  pose_waiting?: string | null;
  pose?: RobotPoseReport | null;
  roll_call?: {
    available?: boolean;
    request_id?: string;
    node_uid?: string;
    phase?: import("../api.js").RobotRollCallPhase;
    reason?: string;
  } | null;
} {
  return parseAnnotation(annotation, {});
}

// The vendor codes behind a robot not being what is wanted: the errors of its fault, or the last error codes a driver
// that falls at once fell on (waiting "…; last error codes 12244050"); "" for none.
export function robotPowerCodes(annotation?: string): string {
  const power = robotPowerNote(annotation);
  return power.errors?.length
    ? power.errors.join(",")
    : (power.waiting?.match(/last error codes ([\d,]+)/)?.[1] ?? "");
}

// Where the robot is with a maintenance its Addon does by itself while nobody uses it (a restart its node profile
// needs or a person asked for, the Orin's switch of a payload): waiting | queued | lowering | acting | failed; ""
// where there is none. What it is and why it waits is the Node's annotation rlark.io/maintenance.
export function robotMaintenanceState(labels?: Record<string, string>): string {
  const state = labels?.["rlark.io/maintenance-state"] ?? "";
  return state === "none" ? "" : state;
}

const maintenanceStates: Record<string, [string, string]> = {
  waiting: ["要做，在等（有人在用、没轮到或急停）", "Due, waiting (in use, not its turn, or stopped)"],
  queued: ["排队中", "Queued"],
  lowering: ["正在降下来（停驱动、下电）", "Coming down (driver, motors)"],
  acting: ["进行中", "Under way"],
  failed: ["失败，已恢复原期望", "Failed, back at its desired state"],
};

export function robotMaintenanceLabel(state: string, zh: boolean): string {
  return maintenanceStates[state]?.[zh ? 0 : 1] ?? state;
}

// ok | failed | pending (none yet); "" where the node's Addon does not report one.
export function robotSelfCheckState(labels?: Record<string, string>): string {
  return labels?.["rlark.io/self-check-state"] ?? "";
}

// What the robot's last self-check failed on, "相机 head 没有帧" each (the annotation rlark.io/self-check).
export function robotSelfCheckFailures(annotation?: string): string[] {
  return annotation
    ? (
        JSON.parse(annotation) as { failed: { name: string; detail: string }[] }
      ).failed.map((item) => `${item.name} ${item.detail}`)
    : [];
}

const selfCheckStates: Record<string, string> = { ok: "通过", failed: "没过", pending: "还没有结果" };

export function robotSelfCheckLabel(state: string, zh: boolean): string {
  return (zh && selfCheckStates[state]) || state;
}

// A robot the controls act on: its RLark Node and the labels its power service reports on it.
export interface ControlledRobot {
  key: string;
  node: string;
  namespace: string;
  labels?: Record<string, string>;
  // Its annotation rlark.io/power.
  powerNote?: string;
}

// A robot's RLark Node as the robot controls take it.
// A robot its vendor holds has its tunnel and no kubelet.
export const heldByVendor = (node: CRDNode) =>
  node.metadata.labels?.["rlark.io/robot-holder"] === "vendor";

export const controlledRobot = (node: CRDNode): ControlledRobot => ({
  key: `${node.metadata.namespace ?? ""}/${node.metadata.name}`,
  node: node.metadata.name,
  namespace: node.metadata.namespace ?? "",
  labels: node.metadata.labels,
  powerNote: node.metadata.annotations?.["rlark.io/power"],
});

// The robot's repair pipeline as its power service reports it (annotation rlark.io/repair, repair.py): the steps
// tried in turn while a fault stays (driver, power, reboot, call), each with what the robot showed at it.
export interface RobotRepairStep {
  step: string;
  at: number;
  ended_at: number | null;
  result: string;
  evidence: string;
  verdict?: string;
}
export interface RobotRepair {
  phase:
    | "idle"
    | "waiting"
    | "acting"
    | "verifying"
    | "repaired"
    | "called"
    | "acknowledged";
  cause: string;
  steps: RobotRepairStep[];
  waiting: string;
  started_at: number | null;
  history: {
    started_at: number | null;
    cause: string;
    phase: string;
    steps: string[];
  }[];
}

export function robotRepair(annotation?: string): RobotRepair | null {
  return parseAnnotation<RobotRepair | null>(annotation, null);
}

const repairSteps: Record<string, [string, string]> = {
  driver: ["重启驱动", "Driver restart"],
  power: ["下电再上电", "Power cycle"],
  reboot: ["整机重启", "Machine restart"],
  call: ["呼叫现场", "Call the site"],
};

export function robotRepairStepLabel(step: string, zh: boolean): string {
  return repairSteps[step]?.[zh ? 0 : 1] ?? step;
}

const repairTags: Record<string, { text: [zh: string, en: string]; tone: "warning" | "alert"; showsStep?: boolean }> = {
  called: { text: ["自动修复失败，已呼叫", "Repair failed, calling"], tone: "alert" },
  acknowledged: { text: ["故障，待现场处理", "Fault, awaiting the site"], tone: "alert" },
  waiting: { text: ["待修复", "Repair waits"], tone: "warning" },
  acting: { text: ["修复中", "Repairing"], tone: "warning", showsStep: true },
  verifying: { text: ["验证中", "Verifying"], tone: "warning", showsStep: true },
};

// The card's tag for a pipeline under way or one that ended in a call; none when idle or repaired.
export function robotRepairTag(
  repair: RobotRepair | null,
  zh: boolean,
): { text: string; tone: "warning" | "alert"; title: string } | null {
  const tag = repair && repairTags[repair.phase];
  if (!repair || !tag) return null;
  const language = zh ? 0 : 1;
  const colon = zh ? "：" : ": ";
  const done = repair.steps
    .map((item) => `${robotRepairStepLabel(item.step, zh)}${colon}${item.verdict || item.result || "…"}`)
    .join(zh ? "；" : "; ");
  const title = [
    `${zh ? "故障" : "Fault"}${colon}${repair.cause}`,
    done,
    repair.waiting && `${zh ? "等待" : "Waiting"}${colon}${repair.waiting}`,
  ]
    .filter(Boolean)
    .join("\n");
  const step = repair.steps[repair.steps.length - 1]?.step ?? "";
  const text = tag.text[language] + (tag.showsStep ? `${colon}${robotRepairStepLabel(step, zh)}` : "");
  return { text, tone: tag.tone, title };
}

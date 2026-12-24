import { bilingual, type ZhEn } from "../i18n.js";
import { parseAnnotation } from "./annotation.js";

// Where the robot is with a maintenance its Addon does by itself while nobody uses it (a restart its node profile
// needs or a person asked for, the Orin's switch of a payload): waiting | lowering | acting | failed; ""
// where there is none. What it is and why it waits is the Node's annotation rlark.io/maintenance.
export function robotMaintenanceState(labels?: Record<string, string>): string {
  const state = labels?.["rlark.io/maintenance-state"] ?? "";
  return state === "none" ? "" : state;
}

const maintenanceStates: Record<string, ZhEn> = {
  waiting: ["要做，在等（有人在用、没轮到或急停）", "Due, waiting (in use, not its turn, or stopped)"],
  lowering: ["正在降下来（停驱动、下电）", "Coming down (driver, motors)"],
  acting: ["进行中", "Under way"],
  failed: ["失败，已恢复原期望", "Failed, back at its desired state"],
};

export function robotMaintenanceLabel(state: string, zh: boolean): string {
  const label = maintenanceStates[state];
  return label ? bilingual(zh)(...label) : state;
}

// ok | failed | pending (none yet); "" where the node's Addon does not report one.
export function robotSelfCheckState(labels?: Record<string, string>): string {
  return labels?.["rlark.io/self-check-state"] ?? "";
}

// What the robot's last self-check failed on, "相机 head 没有帧" each (the annotation rlark.io/self-check).
export function robotSelfCheckFailures(annotation?: string): string[] {
  const report = parseAnnotation<{ failed: { name: string; detail: string }[] }>(annotation, { failed: [] });
  return report.failed.map((item) => `${item.name} ${item.detail}`);
}

const selfCheckStates: Record<string, ZhEn> = {
  ok: ["通过", "ok"],
  failed: ["没过", "failed"],
  pending: ["还没有结果", "pending"],
};

export function robotSelfCheckLabel(state: string, zh: boolean): string {
  return bilingual(zh)(...(selfCheckStates[state] ?? [state, state]));
}

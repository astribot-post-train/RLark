import { bilingual, labelOf, type ZhEn } from "../i18n.js";
import { parseAnnotation } from "./annotation.js";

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

// Who has a robot call for people: RLark, or the robot itself once its repair gave up.
export function robotCall(annotations?: Record<string, string>) {
  const repairPhase = robotRepair(annotations?.["rlark.io/repair"])?.phase;
  return {
    fromRLark: annotations?.["rlark.io/robot-call"] === "true",
    byItself: repairPhase === "called",
    repairPhase,
  };
}

const repairSteps: Record<string, ZhEn> = {
  driver: ["重启驱动", "Driver restart"],
  power: ["下电再上电", "Power cycle"],
  reboot: ["整机重启", "Machine restart"],
  call: ["呼叫现场", "Call the site"],
};

export function robotRepairStepLabel(step: string, zh: boolean): string {
  return labelOf(repairSteps, step, zh);
}

const repairTags: Record<string, { text: ZhEn; tone: "warning" | "alert"; showsStep?: boolean }> = {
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
  const t = bilingual(zh);
  const colon = t("：", ": ");
  const done = repair.steps
    .map((item) => `${robotRepairStepLabel(item.step, zh)}${colon}${item.verdict || item.result || "…"}`)
    .join(t("；", "; "));
  const title = [
    `${t("故障", "Fault")}${colon}${repair.cause}`,
    done,
    repair.waiting && `${t("等待", "Waiting")}${colon}${repair.waiting}`,
  ]
    .filter(Boolean)
    .join("\n");
  const step = repair.steps.at(-1)?.step ?? "";
  const text = t(...tag.text) + (tag.showsStep ? `${colon}${robotRepairStepLabel(step, zh)}` : "");
  return { text, tone: tag.tone, title };
}

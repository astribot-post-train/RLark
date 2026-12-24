import type { NodeOperation } from "../api.js";
import { bilingual, type ZhEn } from "../i18n.js";
import { machineJoinSteps } from "./machineJoin.js";
import { isOperationTerminal, operationReason } from "./nodeOperation.js";

// A robot rejoin is one NodeOperation, isolated by the cluster, the node and the task id the Gateway returns.
// The card never invents a phase: it renders this record, and a refresh reads the same record back.

export interface RejoinRobot {
  clusterID: string;
  nodeName: string;
}

// The rejoin the page waits for on a robot.
export interface RobotRejoinTrack extends RejoinRobot {
  operationName: string;
}

// The stages of a rejoin (operationStages, astribot/station/controller/node_operation.go).
const rejoinStages = ["Preflight", "VerifyNode", "VerifyRLark"];

// The stage under way: the one after the last completed, "" when all are.
function rejoinStageLabel(completed: string | undefined, zh: boolean): string {
  const current = rejoinStages[rejoinStages.indexOf(completed ?? "") + 1];
  const step = machineJoinSteps.find(({ name }) => name === current);
  return step ? bilingual(zh)(step.zh, step.en) : "";
}

const rejoinPhases = ["Running", "Succeeded", "Failed", "Blocked"] as const;
type RejoinPhase = "Pending" | (typeof rejoinPhases)[number];

// Pending until the operation reports one of the phases the card knows.
export function rejoinPhase(operation: NodeOperation | undefined): RejoinPhase {
  return rejoinPhases.find((phase) => phase === operation?.status?.phase) ?? "Pending";
}

// The failure the operator can act on, bounded: the output of a machine can be long.
export const rejoinConditionReason = (operation: NodeOperation) => operationReason(operation, ": ").slice(0, 400);

const rejoinLabels: Record<RejoinPhase, ZhEn> = {
  Succeeded: ["重接完成", "Rejoin finished"],
  Failed: ["重接失败", "Rejoin failed"],
  Blocked: ["重接被阻断", "Rejoin blocked"],
  Running: ["重接进行中", "Rejoin in progress"],
  Pending: ["重接已提交", "Rejoin submitted"],
};

export interface RobotRejoinObservation {
  phase: string;
  text: string;
  title: string;
  alert: boolean;
}

export function describeRejoin(
  phase: RejoinPhase,
  stage: string | undefined,
  reason: string,
  zh: boolean,
): RobotRejoinObservation {
  const t = bilingual(zh);
  const step = rejoinStageLabel(stage, zh);
  const label = t(...rejoinLabels[phase]);
  const alert = phase === "Failed" || phase === "Blocked";
  let text = label;
  if (alert && reason) text = `${label}${t("：", ": ")}${reason}`;
  else if (phase !== "Succeeded" && step) text = `${label} · ${step}`;
  return { phase, text, title: text, alert };
}

export interface RobotRejoinCardState {
  submitting?: boolean;
  error?: string;
  track?: RobotRejoinTrack;
  // As GET /node-operations answered. The rejoin POST body is a sketch, always Pending, and is not kept here.
  operation?: NodeOperation;
}

// True while a click is in flight, or a task is accepted and not yet terminal. An error or a finished phase can be
// clicked again, but an error about an operation that still runs does not free the button.
export function rejoinBusy(task: RobotRejoinCardState | undefined): boolean {
  if (!task) return false;
  if (task.submitting) return true;
  if (task.operation) return !isOperationTerminal(task.operation.status?.phase);
  return Boolean(task.track) && !task.error;
}

// What the page state has to change for: a new task, a new phase bucket, or an error. A stage change inside Running is not one of these.
export function rejoinCoarseKey(task: RobotRejoinCardState | undefined): string {
  if (!task) return "";
  return [
    task.submitting ? "1" : "0",
    task.error ?? "",
    task.track?.operationName ?? "",
    task.operation ? rejoinPhase(task.operation) : "",
  ].join("\u001f");
}

// The line the card draws. The POST sketch is not a phase: until GET confirms the object, the card says it is reading that name.
export function rejoinObservation(
  { operation, error, track }: RobotRejoinCardState,
  zh: boolean,
): RobotRejoinObservation {
  const t = bilingual(zh);
  if (operation)
    return describeRejoin(rejoinPhase(operation), operation.status?.stage, rejoinConditionReason(operation), zh);
  if (error) return { phase: "Failed", text: error, title: error, alert: true };
  if (track) {
    const name = track.operationName;
    const text = t(`重接已接受，正在读取 ${name}`, `Rejoin accepted, reading ${name}`);
    return { phase: "Pending", text, title: name, alert: false };
  }
  const text = t("正在提交重接…", "Submitting rejoin…");
  return { phase: "submitting", text, title: text, alert: false };
}

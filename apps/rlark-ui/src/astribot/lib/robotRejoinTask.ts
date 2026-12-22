import type { NodeOperation } from "../api.js";
import { bilingual } from "../i18n.js";
import { machineJoinSteps } from "./machineJoin.js";
import type { Machine } from "./machine.js";

// A robot rejoin is one NodeOperation, isolated by the cluster, the node and the task id the Gateway returns.
// The card never invents a phase: it renders this record, and a refresh reads the same record back.

const STORAGE_KEY = "rlark.robot-rejoin.v1";
const TERMINAL = new Set(["Succeeded", "Failed", "Blocked"]);
const SHOWN_FOR_MS = 24 * 60 * 60 * 1000;

export interface RobotRejoinTrack {
  clusterID: string;
  nodeName: string;
  machineName: string;
  requestID: string;
  operationName: string;
}

export function isRejoinTerminal(phase: string | undefined): boolean {
  return TERMINAL.has(phase ?? "");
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

// The failure the operator can act on: the latest condition that says why, bounded, with no extra text added.
export function rejoinConditionReason(operation: NodeOperation | undefined): string {
  const conditions = operation?.status?.conditions ?? [];
  const said = (condition: (typeof conditions)[number] | undefined) =>
    [condition?.reason, condition?.message]
      .map((part) => part?.trim() ?? "")
      .filter(Boolean)
      .join(": ")
      .slice(0, 400);
  const failed = [...conditions].reverse().find(
    (condition) =>
      (condition.status === "False" || condition.type === "Failed" || condition.type === "Blocked") && said(condition),
  );
  return said(failed ?? conditions.at(-1));
}

const rejoinLabels: Record<RejoinPhase, [zh: string, en: string]> = {
  Succeeded: ["重接完成", "Rejoin finished"],
  Failed: ["重接失败", "Rejoin failed"],
  Blocked: ["重接被阻断", "Rejoin blocked"],
  Running: ["重接进行中", "Rejoin in progress"],
  Pending: ["重接已提交", "Rejoin submitted"],
};

export function describeRejoin(
  phase: RejoinPhase,
  stage: string | undefined,
  reason: string,
  zh: boolean,
): { text: string; title: string; alert: boolean } {
  const t = bilingual(zh);
  const step = rejoinStageLabel(stage, zh);
  const label = t(...rejoinLabels[phase]);
  const alert = phase === "Failed" || phase === "Blocked";
  let text = label;
  if (alert && reason) text = `${label}${t("：", ": ")}${reason}`;
  else if (phase !== "Succeeded" && step) text = `${label} · ${step}`;
  return { alert, title: text, text };
}

// The Gateway prefixes the request id of a rejoin's Join with "rejoin-".
// clusterID is required: an operation that does not name this cluster is another task.
export function isRobotRejoinOperation(
  operation: NodeOperation,
  clusterID: string,
  nodeName: string,
): boolean {
  const { action, requestID } = operation.spec;
  return (
    action === "Join" &&
    operation.spec.nodeName === nodeName &&
    operation.spec.clusterID === clusterID &&
    Boolean(requestID?.startsWith("rejoin-"))
  );
}

export interface RobotRejoinCardState {
  submitting?: boolean;
  error?: string;
  track?: RobotRejoinTrack;
  operation?: NodeOperation;
  // True only after GET /node-operations/{name} returned this object. The rejoin POST body is a sketch, always Pending.
  confirmed?: boolean;
}

// True while a click is in flight, or a task is accepted and not yet terminal. An error or a finished phase can be clicked again.
export function rejoinBusy(task: RobotRejoinCardState | undefined): boolean {
  if (!task) return false;
  if (task.submitting) return true;
  const running = task.track !== undefined && !(task.confirmed && isRejoinTerminal(task.operation?.status?.phase));
  // An error frees the button unless the task it is about is confirmed and still running.
  return task.error ? running && Boolean(task.confirmed && task.operation) : running;
}

// What the page state has to change for: a new task, a new phase bucket, or an error. A stage change inside Running is not one of these.
export function rejoinCoarseKey(
  task: RobotRejoinCardState | undefined,
): string {
  if (!task) return "";
  const phase =
    task.confirmed && task.operation ? rejoinPhase(task.operation) : "";
  return [
    task.submitting ? "1" : "0",
    task.error ?? "",
    task.track?.operationName ?? "",
    task.confirmed ? "1" : "0",
    phase,
  ].join("\u001f");
}

export interface RobotRejoinObservation {
  phase: string;
  text: string;
  title: string;
  alert: boolean;
}

// The line the card draws. The POST sketch is not a phase: until GET confirms the object, the card says it is reading that name.
export function rejoinObservation(
  task: RobotRejoinCardState,
  zh: boolean,
): RobotRejoinObservation {
  const t = bilingual(zh);
  const operation = task.confirmed ? task.operation : undefined;
  if (task.submitting && !task.track) {
    const text = t("正在提交重接…", "Submitting rejoin…");
    return { phase: "submitting", text, title: text, alert: false };
  }
  if (operation) {
    const phase = rejoinPhase(operation);
    return { phase, ...describeRejoin(phase, operation.status?.stage, rejoinConditionReason(operation), zh) };
  }
  if (task.error) return { phase: "Failed", text: task.error, title: task.error, alert: true };
  if (task.track) {
    const name = task.track.operationName;
    const text = t(`重接已接受，正在读取 ${name}`, `Rejoin accepted, reading ${name}`);
    return { phase: "Pending", text, title: name, alert: false };
  }
  const text = t("正在准备重接…", "Preparing rejoin…");
  return { phase: "Pending", text, title: text, alert: false };
}

// Follow a Station list's continue token to its last page.
export async function readOperationPages(
  readPage: (pageToken: string | undefined) => Promise<{ items: NodeOperation[]; continue?: string }>,
): Promise<NodeOperation[]> {
  const items: NodeOperation[] = [];
  let pageToken: string | undefined;
  do {
    const page = await readPage(pageToken);
    items.push(...page.items);
    pageToken = page.continue;
  } while (pageToken);
  return items;
}

function createdAt(operation: NodeOperation): number {
  return Date.parse(operation.metadata.creationTimestamp ?? "") || 0;
}

// The task for this cluster and node only. A stored id that still runs wins; otherwise the newest non-terminal rejoin,
// then the newest terminal one that is still worth showing: one that succeeded says nothing about a robot that is
// offline again, unless this page waits for it. Another node's operation is never selected.
export function pickRejoinOperation(
  operations: NodeOperation[],
  clusterID: string,
  nodeName: string,
  operationName: string | undefined,
  now: number,
  stored: boolean,
): NodeOperation | undefined {
  const running = (operation: NodeOperation) => !isRejoinTerminal(operation.status?.phase);
  const mine = operations.filter((operation) => isRobotRejoinOperation(operation, clusterID, nodeName));
  const active = mine.filter(running);
  const named = active.find((operation) => operation.metadata.name === operationName);
  if (named) return named;
  const newest = (candidates: NodeOperation[]) =>
    [...candidates].sort((a, b) => createdAt(a) - createdAt(b)).at(-1);
  if (active.length) return newest(active);
  const ended = newest(mine.filter((operation) => stored || now - createdAt(operation) < SHOWN_FOR_MS));
  return ended?.status?.phase === "Succeeded" && !stored ? undefined : ended;
}

// One joined robot Machine for this cluster and node. Zero or several means the card must not guess.
export function machinesForRejoin(
  machines: Machine[],
  clusterID: string,
  nodeName: string,
): Machine[] {
  return machines.filter(
    (machine) =>
      (machine.phase === "Joined" ||
        (machine.phase === "Admitted" &&
          ["Failed", "Blocked"].includes(machine.join?.phase ?? ""))) &&
      machine.node_name === nodeName &&
      machine.machine_type !== "Server" &&
      (machine.cluster_id === clusterID ||
        machine.admit_cluster_id === clusterID),
  );
}

const DNS_LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

export function robotModelForRejoin(
  model: string | undefined,
): string | undefined {
  const value = (model ?? "").trim().toLowerCase();
  return DNS_LABEL.test(value) ? value : undefined;
}

// A DNS label the rejoin API accepts as request_id. The clock and the random nibble keep two clicks apart.
export function newRejoinRequestID(
  now = Date.now(),
  rand = Math.random(),
): string {
  const nibble = Math.floor(rand * 36).toString(36);
  return `card${now.toString(36)}${nibble}`;
}

// The page alone writes these records, each from an operation isRobotRejoinOperation accepted; an unreadable value
// starts afresh.
export function readRejoinTracks(storage: Pick<Storage, "getItem">): RobotRejoinTrack[] {
  try {
    return JSON.parse(storage.getItem(STORAGE_KEY) ?? "[]");
  } catch {
    return [];
  }
}

const tracksWithout = (storage: Pick<Storage, "getItem">, clusterID: string, nodeName: string) =>
  readRejoinTracks(storage).filter((track) => track.clusterID !== clusterID || track.nodeName !== nodeName);

export function writeRejoinTrack(storage: Pick<Storage, "getItem" | "setItem">, track: RobotRejoinTrack): void {
  storage.setItem(STORAGE_KEY, JSON.stringify([...tracksWithout(storage, track.clusterID, track.nodeName), track]));
}

export function removeRejoinTrack(storage: Pick<Storage, "getItem" | "setItem">, clusterID: string, nodeName: string): void {
  storage.setItem(STORAGE_KEY, JSON.stringify(tracksWithout(storage, clusterID, nodeName)));
}

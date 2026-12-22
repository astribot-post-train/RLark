import type { NodeOperation, StationItem } from "../api.js";
import type { ZhEn } from "../i18n.js";
import type { CRDPod } from "../../types.js";

// The Kubernetes Node UID RLark verified for a node: its record's, unless the
// node was removed or another Node reports under the name (Conflict). Empty,
// the node is removed by its name: the Node its cluster has, or, when it has
// none, what RLark keeps of the name.
export function verifiedNodeUID(
  stations: StationItem[],
  namespace: string,
  nodeName: string,
): string {
  const station = stations.find(
    (item) =>
      item.metadata.namespace === namespace && item.metadata.name === nodeName,
  );
  return station &&
    !station.spec.retired &&
    station.status?.node?.state !== "Conflict"
    ? station.spec.nodeUID
    : "";
}

// The RLark pods on the node that the removal stops; their tasks start
// them again elsewhere.
export function podsToStop(
  pods: CRDPod[],
  namespace: string,
  nodeName: string,
): string[] {
  return pods
    .filter(
      (pod) =>
        pod.status?.node === nodeName &&
        (pod.metadata?.namespace ?? "") === namespace &&
        !["Succeeded", "Failed"].includes(pod.status?.phase ?? ""),
    )
    .map(
      (pod) =>
        pod.spec?.taskName || pod.spec?.podName || pod.metadata?.name || "",
    )
    .sort();
}

export function removalWorkloadPreview(
  pods: string[],
  limit: number,
): { visible: string[]; hiddenCount: number } {
  return { visible: pods.slice(0, limit), hiddenCount: Math.max(0, pods.length - limit) };
}

const stageLabels: Record<string, ZhEn> = {
  Preflight: ["检查", "Checking"],
  PowerOff: ["机器人下电", "Powering the robot off"],
  Drain: ["清空节点", "Draining"],
  RemovePeer: ["移出隧道", "Leaving the tunnel"],
  Reset: ["重置机器", "Resetting the machine"],
  DeleteNode: ["删除节点对象", "Deleting the Node"],
  VerifyRemoval: ["确认已删除", "Verifying"],
};
// The stages of a removal, in the order the NodeOperation goes through them.
export const removalStages = Object.keys(stageLabels);

export function removalStageLabel(stage: string, zh: boolean): string {
  return stageLabels[stage]?.[zh ? 0 : 1] ?? stage;
}

// How many stages are done: a NodeOperation names the last one it completed.
export function removalStagesDone(completed: string | undefined): number {
  return completed ? removalStages.indexOf(completed) + 1 : 0;
}

const terminalPhases = new Set(["Succeeded", "Failed", "Blocked"]);
const maxRemovalAgeMs = 24 * 60 * 60 * 1000;

export function removalOutcome(
  operation: NodeOperation,
): "active" | "succeeded" | "failed" {
  if (operation.status?.phase === "Succeeded") return "succeeded";
  return removalIsActive(operation) ? "active" : "failed";
}

export function removalIsActive(operation: NodeOperation): boolean {
  return !terminalPhases.has(operation.status?.phase ?? "");
}

export function removalStageProgress(stage: string | undefined): number {
  return Math.round((removalStagesDone(stage) / removalStages.length) * 100);
}

const progressing = (operation: NodeOperation) =>
  operation.status?.conditions?.find((condition) => condition.type === "Progressing");

// Since the last completed stage, or since it was asked for while none is.
export function removalNoProgressMs(
  operation: NodeOperation,
  now = Date.now(),
): number | undefined {
  if (!removalIsActive(operation)) return undefined;
  const since = Date.parse(progressing(operation)?.lastTransitionTime ?? operation.metadata.creationTimestamp ?? "");
  return Number.isFinite(since) ? Math.max(0, now - since) : undefined;
}

export function removalLooksStuck(
  operation: NodeOperation,
  now = Date.now(),
): boolean {
  return (removalNoProgressMs(operation, now) ?? 0) > 10 * 60 * 1000;
}

export function removalOperationKey(
  clusterID: string,
  nodeName: string,
): string {
  return `${clusterID}/${nodeName}`;
}

export function latestRemovalOperation(
  operations: NodeOperation[],
  nodeName: string,
): NodeOperation | undefined {
  return operations
    .filter(
      (operation) =>
        operation.spec.action === "Remove" &&
        operation.spec.nodeName === nodeName,
    )
    .sort(
      (left, right) =>
        (Date.parse(right.metadata.creationTimestamp ?? "") || 0) -
        (Date.parse(left.metadata.creationTimestamp ?? "") || 0),
    )[0];
}

// Whether an operation of a node's name is about the node listed now: a removal that ended a day ago is history, and
// one that succeeded before the listed node was created removed another machine.
export function removalAppliesToNode(
  operation: NodeOperation,
  nodeCreationTimestamp?: string,
  now = Date.now(),
): boolean {
  if (removalIsActive(operation)) return true;
  const createdAt = Date.parse(operation.metadata.creationTimestamp ?? "");
  if (!Number.isFinite(createdAt) || now - createdAt > maxRemovalAgeMs) return false;
  const nodeIsNewer = Date.parse(nodeCreationTimestamp ?? "") > createdAt;
  return !(operation.status?.phase === "Succeeded" && nodeIsNewer);
}

const pollDelaysMs = [3000, 6000, 12000, 30000];

export function removalNextPollDelayMs(
  failureCount: number,
  random = Math.random,
): number {
  const base = pollDelaysMs[Math.min(failureCount, pollDelaysMs.length) - 1];
  return Math.round(base * (0.8 + random() * 0.4));
}

export function removalFailureMessage(operation: NodeOperation): string {
  const condition = progressing(operation);
  return (
    [condition?.reason, condition?.message].filter(Boolean).join(" · ") ||
    operation.status?.phase ||
    "Removal failed"
  );
}

export interface StoredRemoval {
  clusterID: string;
  nodeName: string;
  operationName: string;
  startedAt: number;
}

// This page alone writes the records: only their age is checked, and an unreadable value starts afresh. A record without
// an operation is of a request the reload cut off: the server's list says whether it was accepted.
export function parseStoredRemovals(value: string | null, now = Date.now()): StoredRemoval[] {
  try {
    return (JSON.parse(value ?? "[]") as StoredRemoval[])
      .filter((item) => item.operationName && now >= item.startedAt && now - item.startedAt <= maxRemovalAgeMs)
      .slice(0, 10);
  } catch {
    return [];
  }
}

// The site nodes a phase filter shows: every one that was not removed, or those of the phase asked for. A removed
// node's record is no node of the site: the list leaves it out unless it is asked for.
export function stationsOfPhase(
  items: StationItem[],
  phase: string,
): StationItem[] {
  if (phase === "Retired") return items.filter((item) => item.spec.retired);
  return items.filter(
    (item) =>
      !item.spec.retired && (!phase || item.status?.node?.state === phase),
  );
}

export function stationHasNodeUIDConflict(item: StationItem): boolean {
  return (
    item.status?.node?.state === "Conflict" &&
    item.status.node.conditions?.some(
      (condition) =>
        condition.type === "IdentityMatched" &&
        condition.status === "False" &&
        condition.reason === "NodeUIDChanged",
    ) === true
  );
}

export function durationLabel(milliseconds: number, zh: boolean): string {
  const totalMinutes = Math.floor(milliseconds / 60_000);
  const hours = Math.floor(totalMinutes / 60);
  const minutes = totalMinutes % 60;
  if (zh) return hours ? `${hours} 小时 ${minutes} 分钟` : `${totalMinutes} 分钟`;
  return hours ? `${hours}h ${minutes}m` : `${totalMinutes}m`;
}

export function removalStuckState(operation: NodeOperation | undefined, zh: boolean) {
  const stage = operation?.status?.stage;
  const done = removalStagesDone(stage);
  const currentLabel = removalStageLabel(removalStages[Math.min(done, removalStages.length - 1)], zh);
  const completedLabel = stage ? removalStageLabel(stage, zh) : "—";
  const noProgressMs = (operation && removalNoProgressMs(operation)) ?? 0;
  const stuck = operation !== undefined && removalLooksStuck(operation);
  return { stage, currentLabel, completedLabel, done, stuck, noProgressMs };
}

// A record an administrator may delete: its node was removed, another Node reports under its name, or its node
// does not report and RLark has no Node of the name (hasNode).
export function stationDeletable(item: StationItem, hasNode: boolean): boolean {
  if (stationHasNodeUIDConflict(item)) return Boolean(item.metadata.uid);
  const state = item.status?.node?.state;
  return (
    item.spec.retired === true ||
    state === "Conflict" ||
    (!hasNode && state !== "Bound")
  );
}

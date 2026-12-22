import { ApiError } from "../../api.js";
import { machinesApi, stationsApi, type NodeOperation } from "../api.js";
import type { bilingual } from "../i18n.js";
import {
  isRejoinTerminal,
  isRobotRejoinOperation,
  machinesForRejoin,
  newRejoinRequestID,
  pickRejoinOperation,
  readOperationPages,
  robotModelForRejoin,
  type RobotRejoinCardState,
  type RobotRejoinTrack,
} from "./robotRejoinTask.js";

// The requests behind a card's rejoin. Each answers with the task the card shows next.

export interface RejoinRobot {
  clusterID: string;
  nodeName: string;
}

// The refusals that mean a rejoin of this robot may be under way already.
const underWayCodes = new Set(["REJOIN_IN_PROGRESS", "JOIN_IN_PROGRESS", "MACHINE_NOT_JOINED"]);

function apiCode(reason: unknown): string {
  const body = reason instanceof ApiError ? (reason.body as { code?: string } | undefined) : undefined;
  return body?.code ?? "";
}

function taskOf(
  { clusterID, nodeName }: RejoinRobot,
  operation: NodeOperation,
  machineName = "",
): RobotRejoinCardState {
  const track = {
    clusterID,
    nodeName,
    machineName,
    requestID: operation.spec.requestID ?? "",
    operationName: operation.metadata.name,
  };
  return { track, operation, confirmed: true };
}

const listOperations = (clusterID: string, signal: AbortSignal) =>
  readOperationPages((pageToken) => stationsApi.listNodeOperations(clusterID, signal, pageToken));

// The clusters' operations, with those the page waits for that a list left out. What cannot be read is left out.
async function readOperations(clusterIDs: Set<string>, tracks: RobotRejoinTrack[], signal: AbortSignal) {
  const operations = new Map<string, NodeOperation[]>();
  await Promise.all(
    [...clusterIDs].map(async (clusterID) => {
      operations.set(clusterID, await listOperations(clusterID, signal).catch(() => []));
    }),
  );
  await Promise.all(
    tracks.map(async ({ clusterID, operationName }) => {
      const listed = operations.get(clusterID)!;
      if (listed.some((operation) => operation.metadata.name === operationName)) return;
      const operation = await stationsApi.getNodeOperation(operationName, clusterID, signal).catch(() => undefined);
      if (operation) listed.push(operation);
    }),
  );
  return operations;
}

// The rejoin each robot's card takes up, by the robot's key: the one the page waits for, else the newest worth showing.
export async function findRejoins(
  robots: Map<string, RejoinRobot>,
  tracks: RobotRejoinTrack[],
  signal: AbortSignal,
): Promise<Map<string, RobotRejoinCardState>> {
  const clusterIDs = new Set([...robots.values(), ...tracks].map((entry) => entry.clusterID));
  const operations = await readOperations(clusterIDs, tracks, signal);
  const found = new Map<string, RobotRejoinCardState>();
  for (const [key, robot] of robots) {
    const { clusterID, nodeName } = robot;
    const track = tracks.find((entry) => entry.clusterID === clusterID && entry.nodeName === nodeName);
    const operation = pickRejoinOperation(
      operations.get(clusterID)!,
      clusterID,
      nodeName,
      track?.operationName,
      Date.now(),
      Boolean(track),
    );
    if (!operation) continue;
    const task = taskOf(robot, operation, track?.machineName);
    found.set(key, track?.operationName === operation.metadata.name ? { ...task, track } : task);
  }
  return found;
}

// The rejoin of this robot that already runs.
async function rejoinUnderWay(robot: RejoinRobot, signal: AbortSignal): Promise<RobotRejoinCardState | undefined> {
  const listed = await listOperations(robot.clusterID, signal);
  const operation = pickRejoinOperation(listed, robot.clusterID, robot.nodeName, undefined, Date.now(), false);
  return operation && !isRejoinTerminal(operation.status?.phase) ? taskOf(robot, operation) : undefined;
}

// Submits one rejoin for the robot's Machine, or takes up the one that already runs.
export async function submitRejoin(
  robot: RejoinRobot,
  modelLabel: string | undefined,
  t: ReturnType<typeof bilingual>,
  signal: AbortSignal,
): Promise<RobotRejoinCardState> {
  const { clusterID, nodeName } = robot;
  const notSubmitted = (message: string): RobotRejoinCardState => ({
    error: t(`重接没有提交：${message}`, `Rejoin was not submitted: ${message}`),
  });
  try {
    const machines = machinesForRejoin((await machinesApi.list("", signal)).items, clusterID, nodeName);
    signal.throwIfAborted();
    if (machines.length > 1)
      return notSubmitted(
        t("有多台 Machine 匹配此集群和节点。", "More than one Machine matches this cluster and node."),
      );
    if (machines.length === 0)
      return (
        (await rejoinUnderWay(robot, signal)) ??
        notSubmitted(
          t("没有找到与此集群和节点匹配的已入网 Machine。", "No joined Machine matches this cluster and node."),
        )
      );
    const requestID = newRejoinRequestID();
    const model = robotModelForRejoin(modelLabel);
    const accepted = await machinesApi.rejoin(
      machines[0].name,
      { cluster_id: clusterID, request_id: requestID, ...(model ? { robot_model: model } : {}) },
      signal,
    );
    if (!isRobotRejoinOperation(accepted, clusterID, nodeName))
      return (
        (await rejoinUnderWay(robot, signal)) ??
        notSubmitted(
          t(
            "重接响应与此集群或节点不符，没有采用。",
            "The rejoin response does not match this cluster or node, so it was not used.",
          ),
        )
      );
    // The 202 body is a sketch with phase Pending. The poll reads the real NodeOperation before any phase is shown.
    return {
      track: { clusterID, nodeName, machineName: machines[0].name, requestID, operationName: accepted.metadata.name },
      confirmed: false,
    };
  } catch (reason) {
    const underWay = underWayCodes.has(apiCode(reason))
      ? await rejoinUnderWay(robot, signal).catch(() => undefined)
      : undefined;
    return underWay ?? notSubmitted((reason as Error).message || t("重接请求失败", "The rejoin request failed"));
  }
}

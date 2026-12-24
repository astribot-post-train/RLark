import { ApiError } from "../../api.js";
import { stationsApi, type NodeOperation } from "../api.js";
import type { bilingual, ZhEn } from "../i18n.js";
import { machinesApi } from "../joiningApi.js";
import type { Machine } from "./machine.js";
import { isOperationTerminal, listNodeOperations } from "./nodeOperation.js";
import { newRequestID } from "./requestID.js";
import {
  machinesForRejoin,
  pickRejoinOperation,
  robotModelForRejoin,
  type RejoinRobot,
  type RobotRejoinCardState,
  type RobotRejoinTrack,
} from "./robotRejoinTask.js";

// The requests behind a card's rejoin. Each answers with the task the card shows next.

// The refusals that mean a rejoin of this robot may be under way already.
const underWayCodes = new Set(["REJOIN_IN_PROGRESS", "JOIN_IN_PROGRESS", "MACHINE_NOT_JOINED"]);

function apiCode(reason: unknown): string {
  const body = reason instanceof ApiError ? (reason.body as { code?: string } | undefined) : undefined;
  return body?.code ?? "";
}

const taskOf = ({ clusterID, nodeName }: RejoinRobot, operation: NodeOperation): RobotRejoinCardState => ({
  track: { clusterID, nodeName, operationName: operation.metadata.name },
  operation,
});

// The clusters' operations, with those the page waits for that a list left out. What cannot be read is left out.
async function readOperations(clusterIDs: Set<string>, tracks: RobotRejoinTrack[], signal: AbortSignal) {
  const operations = new Map<string, NodeOperation[]>();
  await Promise.all(
    [...clusterIDs].map(async (clusterID) => {
      operations.set(clusterID, await listNodeOperations(clusterID, signal).catch(() => []));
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
    const operation = pickRejoinOperation(operations.get(clusterID)!, robot, track, Date.now());
    if (operation) found.set(key, taskOf(robot, operation));
  }
  return found;
}

// The rejoin of this robot that already runs.
async function rejoinUnderWay(robot: RejoinRobot, signal: AbortSignal): Promise<RobotRejoinCardState | undefined> {
  const listed = await listNodeOperations(robot.clusterID, signal);
  const operation = pickRejoinOperation(listed, robot, undefined, Date.now());
  return operation && !isOperationTerminal(operation.status?.phase) ? taskOf(robot, operation) : undefined;
}

// Asks the Gateway for the rejoin. A refusal that means one is under way takes that one up.
async function postRejoin(
  machine: Machine,
  robot: RejoinRobot,
  modelLabel: string | undefined,
  signal: AbortSignal,
): Promise<RobotRejoinCardState> {
  const { clusterID, nodeName } = robot;
  const model = robotModelForRejoin(modelLabel);
  try {
    const accepted = await machinesApi.rejoin(
      machine.name,
      { cluster_id: clusterID, request_id: newRequestID("card"), ...(model ? { robot_model: model } : {}) },
      signal,
    );
    // The 202 body is a sketch with phase Pending. The poll reads the real NodeOperation before any phase is shown.
    return { track: { clusterID, nodeName, operationName: accepted.metadata.name } };
  } catch (refusal) {
    if (!underWayCodes.has(apiCode(refusal))) throw refusal;
    const underWay = await rejoinUnderWay(robot, signal).catch(() => undefined);
    if (!underWay) throw refusal;
    return underWay;
  }
}

const severalMachines: ZhEn = [
  "有多台 Machine 匹配此集群和节点。",
  "More than one Machine matches this cluster and node.",
];
const noMachine: ZhEn = [
  "没有找到与此集群和节点匹配的已入网 Machine。",
  "No joined Machine matches this cluster and node.",
];

// Submits one rejoin for the robot's Machine, or takes up the one that already runs.
export async function submitRejoin(
  robot: RejoinRobot,
  modelLabel: string | undefined,
  t: ReturnType<typeof bilingual>,
  signal: AbortSignal,
): Promise<RobotRejoinCardState> {
  const notSubmitted = (message: string): RobotRejoinCardState => ({
    error: t(`重接没有提交：${message}`, `Rejoin was not submitted: ${message}`),
  });
  try {
    const { items } = await machinesApi.list("", signal);
    signal.throwIfAborted();
    const [machine, another] = machinesForRejoin(items, robot.clusterID, robot.nodeName);
    if (another) return notSubmitted(t(...severalMachines));
    if (machine) return await postRejoin(machine, robot, modelLabel, signal);
    // While a join runs, its Machine does not count as joined.
    const underWay = await rejoinUnderWay(robot, signal);
    return underWay ?? notSubmitted(t(...noMachine));
  } catch (reason) {
    return notSubmitted((reason as Error).message || t("重接请求失败", "The rejoin request failed"));
  }
}

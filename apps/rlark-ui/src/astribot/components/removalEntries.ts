import type { NodeOperation } from "../api";
import { operationCreatedAt } from "../lib/nodeOperation";
import { latestRemovalOperation, parseStoredRemovals, removalAppliesToNode, removalOutcome } from "../lib/nodeRemoval";
import { clusterNodeKey } from "../lib/stationKeys";
import type { RemovalEntry } from "./removalProgressContext";

export type RemovalOutcome = ReturnType<typeof removalOutcome>;

export const entryKey = (entry: RemovalEntry) => clusterNodeKey(entry.clusterID, entry.nodeName);

export const entryAt = (entries: RemovalEntry[], key: string) => entries.find((entry) => entryKey(entry) === key);

export const withoutKey = (entries: RemovalEntry[], key: string) => entries.filter((entry) => entryKey(entry) !== key);

// No answer to its request has come yet.
const isBeingAsked = ({ operation, operationName }: RemovalEntry) => !operation && !operationName;

// Kept over a reload by its operation's name; the server's list has not shown the operation since.
const awaitsOperation = ({ operation, operationName }: RemovalEntry) => !operation && Boolean(operationName);

// A removal whose operation is not known here counts as running.
export const entryOutcome = ({ operation }: RemovalEntry): RemovalOutcome => (operation ? removalOutcome(operation) : "active");

const STORAGE_KEY = "rlark-node-removals-v1";
const DISMISSED_KEY = "rlark-dismissed-node-removals-v1";

export const readStoredRemovals = (): RemovalEntry[] =>
  parseStoredRemovals(sessionStorage.getItem(STORAGE_KEY)).map((entry) => ({ ...entry, nodeUID: "" }));

export function persistRemovals(entries: RemovalEntry[]) {
  const stored = entries.map(({ clusterID, nodeName, operation, operationName, startedAt }) => ({
    clusterID, nodeName, operationName: operation?.metadata.name ?? operationName ?? "", startedAt,
  }));
  sessionStorage.setItem(STORAGE_KEY, JSON.stringify(stored.slice(-10)));
}

// The removals dismissed in this tab, by operation name: the server goes on listing them.
export const readDismissed = () => new Set<string>(JSON.parse(sessionStorage.getItem(DISMISSED_KEY) ?? "[]"));

export const addDismissed = (operationName: string) =>
  sessionStorage.setItem(DISMISSED_KEY, JSON.stringify([...readDismissed(), operationName]));

// What is kept of a removal once the server has it: when it was first seen here stays its start.
function followedEntry(clusterID: string, operation: NodeOperation, existing?: RemovalEntry): RemovalEntry {
  return {
    clusterID,
    nodeName: operation.spec.nodeName,
    nodeUID: operation.spec.nodeUID ?? existing?.nodeUID ?? "",
    startedAt: existing?.startedAt ?? operationCreatedAt(operation),
    operation,
    operationName: operation.metadata.name,
  };
}

// When each listed node of a cluster was created, by its name.
export type NodeCreations = Record<string, string | undefined>;

// The entries with the operation in the place of what was followed for its node, or with nothing for the node when the
// operation is not about the one listed now. The same array when that changes nothing.
export function followOperation(
  entries: RemovalEntry[], clusterID: string, operation: NodeOperation, creations: NodeCreations = {},
): RemovalEntry[] {
  const { nodeName } = operation.spec;
  const key = clusterNodeKey(clusterID, nodeName);
  const existing = entryAt(entries, key);
  if (removalAppliesToNode(operation, creations[nodeName]))
    return [...withoutKey(entries, key), followedEntry(clusterID, operation, existing)];
  return existing ? withoutKey(entries, key) : entries;
}

// The entries after a read of a cluster's operations: each node's latest removal is followed, but for the dismissed ones.
export function followOperations(
  entries: RemovalEntry[], clusterID: string, operations: NodeOperation[], creations?: NodeCreations,
): RemovalEntry[] {
  const dismissed = readDismissed();
  const removals = operations.filter((operation) => operation.spec.action === "Remove");
  let next = entries;
  for (const name of new Set(removals.map((removal) => removal.spec.nodeName))) {
    // While a removal is being asked for, the list still has the one before it.
    const entry = entryAt(entries, clusterNodeKey(clusterID, name));
    if (entry && isBeingAsked(entry)) continue;
    const latest = latestRemovalOperation(removals, name)!;
    if (!dismissed.has(latest.metadata.name)) next = followOperation(next, clusterID, latest, creations);
  }
  // A stored operation the list no longer has was deleted: forget it.
  const listed = new Set(removals.map((removal) => removal.metadata.name));
  const isGone = (entry: RemovalEntry) =>
    entry.clusterID === clusterID && awaitsOperation(entry) && !listed.has(entry.operationName!);
  return next.some(isGone) ? next.filter((entry) => !isGone(entry)) : next;
}

import { parseStoredRemovals, removalOutcome } from "../lib/nodeRemoval";
import { clusterNodeKey } from "../lib/stationKeys";
import type { RemovalEntry } from "./removalProgressContext";

export type RemovalOutcome = ReturnType<typeof removalOutcome>;

export const entryKey = (entry: RemovalEntry) => clusterNodeKey(entry.clusterID, entry.nodeName);

// No answer to its request has come yet.
export const isBeingAsked = ({ operation, operationName }: RemovalEntry) => !operation && !operationName;

// Kept over a reload by its operation's name; the server's list has not shown the operation since.
export const awaitsOperation = ({ operation, operationName }: RemovalEntry) => !operation && Boolean(operationName);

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

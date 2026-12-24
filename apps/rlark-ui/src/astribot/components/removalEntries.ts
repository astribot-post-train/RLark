import { parseStoredRemovals, removalOperationKey, removalOutcome } from "../lib/nodeRemoval";
import type { RemovalEntry } from "./removalProgressContext";

export type RemovalOutcome = ReturnType<typeof removalOutcome>;

export const entryKey = (entry: RemovalEntry) => removalOperationKey(entry.clusterID, entry.nodeName);

// A removal without an operation is still being asked for.
export const entryOutcome = ({ operation }: RemovalEntry): RemovalOutcome => (operation ? removalOutcome(operation) : "active");

const STORAGE_KEY = "rlark-node-removals-v1";
const DISMISSED_KEY = "rlark-dismissed-node-removals-v1";

export const readStoredRemovals = (): RemovalEntry[] =>
  parseStoredRemovals(sessionStorage.getItem(STORAGE_KEY)).map((entry) => ({ ...entry, nodeUID: "" }));

export function persistRemovals(entries: RemovalEntry[]) {
  try {
    const stored = entries.map(({ clusterID, nodeName, operation, operationName, startedAt }) => ({
      clusterID, nodeName, operationName: operation?.metadata.name ?? operationName ?? "", startedAt,
    }));
    sessionStorage.setItem(STORAGE_KEY, JSON.stringify(stored.slice(-10)));
  } catch {
    /* Storage can be unavailable in private browsing. */
  }
}

// The removals dismissed in this tab, by operation name: the server goes on listing them.
export const readDismissed = () => new Set<string>(JSON.parse(sessionStorage.getItem(DISMISSED_KEY) ?? "[]"));

export const addDismissed = (operationName: string) =>
  sessionStorage.setItem(DISMISSED_KEY, JSON.stringify([...readDismissed(), operationName]));

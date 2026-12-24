import { stationsApi, type NodeOperation } from "../api.js";

const terminalPhases = new Set(["Succeeded", "Failed", "Blocked"]);

export function isOperationTerminal(phase: string | undefined): boolean {
  return terminalPhases.has(phase ?? "");
}

// When an operation was asked for; 0 of an object that does not say.
export function operationCreatedAt(operation: NodeOperation): number {
  return Date.parse(operation.metadata.creationTimestamp ?? "") || 0;
}

export const newestOperationFirst = (a: NodeOperation, b: NodeOperation) =>
  operationCreatedAt(b) - operationCreatedAt(a);

export function operationStatusClass(phase?: string): string {
  if (phase === "Succeeded") return "status-online";
  return isOperationTerminal(phase) ? "status-failed" : "status-pending";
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

// Every operation of a cluster, over all pages, in the API's order: by name.
export const listNodeOperations = (clusterID: string, signal?: AbortSignal) =>
  readOperationPages((pageToken) => stationsApi.listNodeOperations(clusterID, signal, pageToken));

// The same, newest first.
export async function readNodeOperations(clusterID: string): Promise<NodeOperation[]> {
  return (await listNodeOperations(clusterID)).sort(newestOperationFirst);
}

// Reads the operation at once and every intervalMs until it ends. A failed read is reported and tried again.
export async function pollNodeOperation(
  name: string,
  clusterID: string,
  options: {
    intervalMs: number;
    maxAttempts: number;
    signal?: AbortSignal;
    onUpdate: (operation: NodeOperation) => void;
    onError: (reason: unknown) => void;
  },
): Promise<NodeOperation | undefined> {
  let latest: NodeOperation | undefined;
  for (let attempt = 0; attempt < options.maxAttempts; attempt++) {
    if (options.signal?.aborted) return latest;
    if (attempt > 0) {
      await new Promise((resolve) => setTimeout(resolve, options.intervalMs));
      if (options.signal?.aborted) return latest;
    }
    try {
      latest = await stationsApi.getNodeOperation(name, clusterID, options.signal);
      options.onUpdate(latest);
      if (isOperationTerminal(latest.status?.phase)) return latest;
    } catch (reason) {
      if (!options.signal?.aborted) options.onError(reason);
    }
  }
  return latest;
}

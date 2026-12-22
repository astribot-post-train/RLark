import { stationsApi, type NodeOperation } from "../api.js";
import { isRejoinTerminal, readOperationPages } from "./robotRejoinTask.js";

export function operationStatusClass(phase?: string): string {
  if (phase === "Succeeded") return "status-online";
  return isRejoinTerminal(phase) ? "status-failed" : "status-pending";
}

// Every operation of a cluster, newest first; the API lists them by name.
export async function readNodeOperations(clusterID: string): Promise<NodeOperation[]> {
  const operations = await readOperationPages((pageToken) =>
    stationsApi.listNodeOperations(clusterID, undefined, pageToken),
  );
  const createdAt = (operation: NodeOperation) => Date.parse(operation.metadata.creationTimestamp ?? "") || 0;
  return operations.sort((a, b) => createdAt(b) - createdAt(a));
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
      if (isRejoinTerminal(latest.status?.phase)) return latest;
    } catch (reason) {
      if (!options.signal?.aborted) options.onError(reason);
    }
  }
  return latest;
}

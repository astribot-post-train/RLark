import { stationsApi, type NodeOperation } from "../api.js";
import { isOperationTerminal, newestOperationFirst } from "./nodeOperation.js";
import { pollSerially } from "./pollSerially.js";
import { readAllPages } from "./readAllPages.js";

// Every operation of a cluster, over all pages, in the API's order: by name.
export const listNodeOperations = (clusterID: string, signal?: AbortSignal) =>
  readAllPages((pageToken) => stationsApi.listNodeOperations(clusterID, signal, pageToken));

// The same, newest first.
export async function readNodeOperations(clusterID: string): Promise<NodeOperation[]> {
  return (await listNodeOperations(clusterID)).sort(newestOperationFirst);
}

// Reads the operation at once and every intervalMs until it ends, maxAttempts are made or signal aborts, and answers
// what was read last. A failed read is reported and tried again.
export function pollNodeOperation(
  name: string,
  clusterID: string,
  { intervalMs, maxAttempts, signal, onUpdate, onError }: {
    intervalMs: number;
    maxAttempts: number;
    signal?: AbortSignal;
    onUpdate: (operation: NodeOperation) => void;
    onError: (reason: unknown) => void;
  },
) {
  return new Promise<NodeOperation | undefined>((resolve) => {
    let latest: NodeOperation | undefined;
    let attempts = 0;
    const stop = pollSerially(async (reading) => {
      attempts++;
      try {
        latest = await stationsApi.getNodeOperation(name, clusterID, reading);
        onUpdate(latest);
      } catch (reason) {
        if (!reading.aborted) onError(reason);
      }
      if (!isOperationTerminal(latest?.status?.phase) && attempts < maxAttempts) return intervalMs;
      resolve(latest);
    });
    signal?.addEventListener("abort", () => {
      stop();
      resolve(latest);
    });
  });
}

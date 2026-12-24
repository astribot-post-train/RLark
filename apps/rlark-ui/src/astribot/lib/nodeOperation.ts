import type { NodeOperation } from "../api.js";

export const isOperationTerminal = (phase: string | undefined) =>
  phase === "Succeeded" || phase === "Failed" || phase === "Blocked";

// When an operation was asked for.
export const operationCreatedAt = (operation: NodeOperation) => Date.parse(operation.metadata.creationTimestamp);

export const newestOperationFirst = (a: NodeOperation, b: NodeOperation) =>
  operationCreatedAt(b) - operationCreatedAt(a);

export const newestOperation = (operations: NodeOperation[]): NodeOperation | undefined =>
  [...operations].sort(newestOperationFirst)[0];

// The one condition station-controller keeps on an operation: since when, and why, it stands where it does.
export const operationProgress = (operation: NodeOperation) =>
  operation.status?.conditions?.find((condition) => condition.type === "Progressing");

// Its reason and message, "" before the first.
export function operationReason(operation: NodeOperation, separator: string): string {
  const progress = operationProgress(operation);
  return progress ? [progress.reason, progress.message].filter(Boolean).join(separator) : "";
}

export function operationStatusClass(phase?: string): string {
  if (phase === "Succeeded") return "status-online";
  return isOperationTerminal(phase) ? "status-failed" : "status-pending";
}

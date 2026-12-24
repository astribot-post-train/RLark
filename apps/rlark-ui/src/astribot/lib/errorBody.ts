import { ApiError } from "../../api.js";

// What the Gateway's refusal says beside its message; empty for an error that is no answer of it.
export function errorBody(error: unknown) {
  const body = error instanceof ApiError ? error.body : undefined;
  return (body ?? {}) as { code?: string; reason?: string; details?: { usedBy?: string } };
}

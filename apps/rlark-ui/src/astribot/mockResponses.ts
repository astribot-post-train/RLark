// What the mock console's routes answer with, and the state they share with RLark's own mock.
import type { CRDNode } from "../types.js";

export const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });

export const refusal = (error: { status: number; message: string }) =>
  json({ code: error.status === 409 ? "RESOURCE_CONFLICT" : "INVALID_REQUEST", message: error.message }, error.status);
export const conflict = (message: string) => refusal({ status: 409, message });
export const notFound = (message = "not found") => json({ code: "RESOURCE_NOT_FOUND", message }, 404);

// The mock's state these routes read and change.
export interface MockState {
  clusterPayload: () => Array<{ id: string; displayName?: string }>;
  nodes: CRDNode[];
  imageRegistries: Array<{ id: string }>;
}

export type Route = (method: string, path: string, request: Request, state: MockState) => Promise<Response | undefined>;

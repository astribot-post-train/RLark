import type { CameraMediaClient } from "../lib/cameras";
import { withWebBase } from "../lib/webBase";
import type { RobotStation } from "./guestStation";

export type Session = { role: string; token: string; user: { username: string } };
export const API_BASE = "/api/v1/rlinf.io/v1alpha1";

// The only calls this page makes; anything else is refused before it leaves the browser. A * is one path segment.
const guestCalls = [
  "GET /api/iam/session",
  "POST /api/iam/logout",
  "GET /api/v1/station/stations",
  "GET /api/v1/station/stations/*/body-state",
  "GET /api/v1/station/stations/*/operations/*",
  `GET ${API_BASE}/nodes/*/cameras`,
  `GET ${API_BASE}/nodes/*/cameras/*`,
  `GET ${API_BASE}/nodes/*/cameras/*/stream`,
  `PUT ${API_BASE}/robots/power`,
  `POST ${API_BASE}/robots/pose`,
  `POST ${API_BASE}/nodes/*/machine-restart`,
].map((call) => call.split("/"));

function isGuestCall(method: string, path: string): boolean {
  const segments = `${method} ${path.split("?")[0]}`.split("/");
  return guestCalls.some(
    (call) =>
      call.length === segments.length &&
      call.every((segment, index) => segment === "*" ? segments[index] !== "" : segment === segments[index]),
  );
}

export async function guestFetch(path: string, options: RequestInit = {}) {
  const method = options.method ?? "GET";
  if (!isGuestCall(method, path)) throw new Error(`请求不在操作员白名单内（${method} ${path}）`);
  return fetch(withWebBase(path), { ...options, cache: "no-store", credentials: "same-origin" });
}

async function guestMediaRequest(path: string, init?: RequestInit) {
  const response = await guestFetch(path, init);
  if (!response.ok) throw new Error(`请求失败（${response.status}）`);
  return response;
}

export const guestCameraMedia: CameraMediaClient = {
  request: guestMediaRequest,
  requestJson: async <T,>(path: string, init?: RequestInit) => (await guestMediaRequest(path, init)).json() as Promise<T>,
};

export async function readJSON<T>(path: string, options: RequestInit = {}): Promise<T> {
  const response = await guestFetch(path, options);
  if (response.status === 401) {
    window.location.replace(withWebBase("/login"));
    throw new Error("会话已失效");
  }
  if (!response.ok) {
    const body: unknown = await response.json().catch(() => undefined);
    throw Object.assign(new Error(`请求失败（${response.status}）`), { body });
  }
  return response.json() as Promise<T>;
}

export async function loadStations(signal: AbortSignal): Promise<RobotStation[]> {
  const items: RobotStation[] = [];
  const query = new URLSearchParams({ limit: "100" });
  for (;;) {
    const page = await readJSON<{ items: RobotStation[]; continue?: string }>(`/api/v1/station/stations?${query}`, { signal });
    items.push(...page.items);
    if (!page.continue) return items;
    query.set("continue", page.continue);
  }
}

export const jsonCommand = (token: string, body: unknown) => ({
  headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` },
  body: JSON.stringify(body),
});

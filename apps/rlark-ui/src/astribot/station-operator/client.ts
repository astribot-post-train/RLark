import type { StationItem } from "../api";
import {
  guestSnapshotCells,
  type CameraCell,
  type CameraMediaClient,
} from "../lib/cameras";
import type { FleetStation } from "../lib/stationFleet";
import { withWebBase } from "../lib/webBase";

export type RobotStation = StationItem & {
  spec: StationItem["spec"] & { clusterID: string };
};
// A station with what the shared fleet views read from it.
export type GuestStation = RobotStation & FleetStation;
export type Session = { role: string; token: string; user: { username: string } };
export type Action = "ready" | "powered" | "off" | "stop" | "restart";
export type Receipt = { status: number; reason: string };
export type TargetRequest = { cluster_id: string; name: string; node_uid: string; request_id: string };
export type TrackedOperation = { target: TargetRequest; action: string; state: string };

export const API_BASE = "/api/v1/rlinf.io/v1alpha1";

export const finalStates = new Set([
  "completed", "stopped", "failed", "refused", "expired", "target-changed", "observation-timeout",
]);
export const statusText: Record<string, string> = {
  queued: "已入队",
  delivered: "已派发，等待设备反馈",
  moving: "回位中",
  stopping: "正在停止",
  completed: "设备已确认完成",
  stopped: "设备已停止",
  failed: "设备执行失败",
  refused: "设备拒绝",
  expired: "指令已过期",
  "target-changed": "节点已更换或离线",
  "observation-timeout": "未收到设备结果",
};
// Why the server did not take one robot's command, by the reason it gives.
export const refusalText: Record<string, string> = {
  "station target no longer matches the requested robot": "机器人已更换、未登记或归厂商使用",
  "station operations unavailable": "操作服务暂时不可用",
  "request ID already used for a different command": "请求编号已被另一条指令占用",
};
export const actionLabels: Record<Action, string> = {
  ready: "上电并启动驱动",
  powered: "保持上电并关闭驱动",
  off: "关闭驱动并下电",
  stop: "停止回位",
  restart: "整机重启",
};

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

export function requestTarget(target: RobotStation, id: string): TargetRequest {
  return { cluster_id: target.spec.clusterID, name: target.metadata.name, node_uid: target.spec.nodeUID, request_id: id };
}

export function guestStationKey(station: StationItem): string {
  return JSON.stringify([station.spec.clusterID, station.metadata.name, station.spec.nodeUID]);
}

// The labels a card reads, made from what the station API reports instead of the Node the guest cannot read.
function guestLabels(station: RobotStation): Record<string, string> {
  const labels: Record<string, string> = { "rlark.io/node-category": "robot" };
  const state = station.status?.node?.powerState;
  if (!state) return labels;
  labels["rlark.io/power-state"] = state;
  if (state === "off" || state === "powered" || state === "ready") labels["rlark.io/power-desired"] = state;
  return labels;
}

const bound = (station: StationItem) => station.status?.node?.state === "Bound";
export const guestSelectable = (station: StationItem) => bound(station) && station.status?.node?.controlsReady === true;
export const guestHoldReady = (station: RobotStation) => bound(station) && station.status?.node?.holdReady === true;
export const guestRestartReady = (station: RobotStation) => bound(station) && station.status?.node?.restartReady === true;

// The station API reports no cameras. A robot that is not bound shows its tile without asking for a frame.
export function guestPictureCells(station: StationItem): CameraCell[] {
  return guestSnapshotCells(undefined, true, bound(station));
}

// The wall shows the head camera alone.
export function guestHeadWallCells(station: StationItem): CameraCell[] {
  return guestPictureCells(station).filter((cell) => cell.view === "head");
}

export function asFleet(station: RobotStation): GuestStation {
  return {
    ...station,
    clusterID: station.spec.clusterID,
    clusterName: station.spec.clusterID,
    labels: guestLabels(station),
  };
}

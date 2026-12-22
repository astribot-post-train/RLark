import type { StationItem } from "../api";
import {
  guestSnapshotCells,
  publishedCameras,
  type CameraCell,
  type CameraMediaClient,
} from "../lib/cameras";
import type { FleetStation } from "../lib/stationFleet";
import { randomUUID } from "../lib/randomUUID";
import { withWebBase } from "../lib/webBase";

export type RobotStation = StationItem & {
  spec: StationItem["spec"] & { clusterID: string };
};
export type Session = { role: string; token: string; user: { username: string } };
export type Action = "ready" | "powered" | "off" | "stop" | "restart";
export type Receipt = { status: number };
export type TargetRequest = { cluster_id: string; name: string; node_uid: string; request_id: string };
export type TrackedOperation = { target: TargetRequest; action: string; state: string };

const POWER_STATES = new Set(["off", "powered", "ready", "estop", "fault", "unknown"]);
const READ = new Set(["GET", "HEAD"]);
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
export const actionLabels: Record<Action, string> = {
  ready: "上电并启动驱动",
  powered: "保持上电并关闭驱动",
  off: "关闭驱动并下电",
  stop: "停止回位",
  restart: "整机重启",
};

// The only calls this page makes; anything else is refused before it leaves the browser.
export function isGuestAllowedRequest(method: string, path: string): boolean {
  const verb = method.toUpperCase();
  const url = path.split("?")[0].replace(/\/+$/, "") || "/";
  const read = READ.has(verb);
  return (url === "/api/iam/session" && read)
    || (/^\/api\/iam\/logout$/.test(url) && verb === "POST")
    || (url === "/api/v1/station/stations" && read)
    || (/^\/api\/v1\/station\/stations\/[^/]+\/(body-state|operations\/[^/]+)$/.test(url) && read)
    || (/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/[^/]+\/cameras(\/[^/]+(\/stream)?)?$/.test(url) && read)
    || (/^\/api\/v1\/rlinf\.io\/v1alpha1\/robots\/power$/.test(url) && verb === "PUT")
    || (/^\/api\/v1\/rlinf\.io\/v1alpha1\/robots\/pose$/.test(url) && verb === "POST")
    || (/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/[^/]+\/machine-restart$/.test(url) && verb === "POST");
}

export async function guestFetch(path: string, options: RequestInit = {}) {
  const method = options.method ?? "GET";
  if (!isGuestAllowedRequest(method, path)) throw new Error(`请求不在操作员白名单内（${method} ${path}）`);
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

export const commandID = randomUUID;

export async function readJSON<T>(path: string, options: RequestInit = {}): Promise<T> {
  const response = await guestFetch(path, options);
  if (response.status === 401) {
    window.location.replace(withWebBase("/login"));
    throw new Error("会话已失效");
  }
  if (!response.ok) throw Object.assign(new Error(`请求失败（${response.status}）`), { status: response.status });
  return response.json() as Promise<T>;
}

export async function loadStations(signal: AbortSignal): Promise<RobotStation[]> {
  const items: RobotStation[] = [];
  const visited = new Set<string>();
  let next: string | undefined;
  do {
    const query = new URLSearchParams({ limit: "100" });
    if (next) query.set("continue", next);
    const page = await readJSON<{ items: RobotStation[]; continue?: string }>(`/api/v1/station/stations?${query}`, { signal });
    items.push(...page.items);
    if (page.continue && visited.has(page.continue)) throw new Error("场站分页游标重复");
    if (page.continue) visited.add(page.continue);
    next = page.continue;
  } while (next);
  return items;
}

export const jsonCommand = (token: string, body: unknown) => ({
  headers: { "Content-Type": "application/json", Authorization: `Bearer ${token}` },
  body: JSON.stringify(body),
});

export function requestTarget(target: RobotStation, id: string): TargetRequest {
  return { cluster_id: target.spec.clusterID, name: target.metadata.name, node_uid: target.spec.nodeUID, request_id: id };
}

// The station's published camera report, when it is one the card can read.
function guestCameraReport(station: RobotStation): string | undefined {
  const raw = station.metadata.annotations?.["rlark.io/cameras"];
  if (!raw) return undefined;
  try {
    const parsed = JSON.parse(raw);
    return parsed?.cameras && typeof parsed.cameras === "object" && !Array.isArray(parsed.cameras) ? raw : undefined;
  } catch {
    return undefined;
  }
}

export function guestStationKey(station: StationItem): string {
  return JSON.stringify([station.spec.clusterID, station.metadata.name, station.spec.nodeUID]);
}

// The labels a card reads, made from what the station API reports instead of the Node the guest cannot read.
function guestLabels(station: RobotStation): Record<string, string> {
  const labels: Record<string, string> = { "rlark.io/node-category": "robot" };
  const state = station.status?.node?.powerState;
  if (!state || !POWER_STATES.has(state)) return labels;
  labels["rlark.io/power-state"] = state;
  if (state === "off" || state === "powered" || state === "ready") labels["rlark.io/power-desired"] = state;
  return labels;
}

const bound = (station: StationItem) => station.status?.node?.state === "Bound";
export const guestSelectable = (station: StationItem) => bound(station) && station.status?.node?.controlsReady === true;
export const guestHoldReady = (station: RobotStation) => bound(station) && station.status?.node?.holdReady === true;
export const guestRestartReady = (station: RobotStation) => bound(station) && station.status?.node?.restartReady === true;

// A robot that is not bound shows its tile without asking for a frame.
export function guestPictureCells(station: RobotStation): CameraCell[] {
  const raw = guestCameraReport(station);
  return guestSnapshotCells(raw ? publishedCameras(raw) : undefined, true, bound(station));
}

// The wall shows the head camera alone.
export function guestHeadWallCells(station: RobotStation): CameraCell[] {
  return guestPictureCells(station).filter((cell) => cell.view === "head");
}

export function asFleet(station: RobotStation): FleetStation {
  const report = guestCameraReport(station);
  return {
    ...station,
    clusterID: station.spec.clusterID,
    clusterName: station.spec.clusterID,
    labels: guestLabels(station),
    annotations: report ? { "rlark.io/cameras": report } : undefined,
  };
}

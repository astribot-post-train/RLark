// A robot's cameras as its model Addon reports them (astribot/s1u/device/cameras.py): the Node's annotation
// rlark.io/cameras (the site-node view's `cameras`), written when a camera's state changes, and the same JSON live
// (rates and ages) from the Gateway's GET .../nodes/{name}/cameras.
import { withQuery } from "../../api.js";
import { bilingual, type ZhEn } from "../i18n.js";
import { parseJSON } from "./parseJSON.js";
import { formatAgo } from "./format.js";

// The views a robot may have, in the order of its camera wall: head, torso / wrist_left, wrist_right.
export const CAMERA_VIEWS = [
  "head",
  "torso",
  "wrist_left",
  "wrist_right",
] as const;
export type CameraView = (typeof CAMERA_VIEWS)[number];

export interface CameraReport {
  // slow: under 10 frames a second for 30 s; stale: no frame for 5 s; absent: none since the service started.
  state: "ok" | "slow" | "stale" | "absent";
  fps: number;
  age_seconds: number | null;
  // Where its recovery is: 0 none, 1 driver restarts, 2 USB reset, 3 stuck (out of the ladder until it has sent for
  // 5 minutes again or moved to another USB port).
  step: number;
  attempts: number;
  next_attempt_at: number | null;
  last_action: string | null;
  // Stuck: why (相机需要断电或 USB 复位, 疑似硬件 when a USB reset did not hold, or the Orin's USB lacks it).
  last_result: string | null;
  // Stuck: what the Orin showed of it (on the USB or not and where, the vendor's camera process, the Orbbec SDK's streams).
  diagnosis: string | null;
  // Where it is on the Orin's USB, null before the Orin is read or while it is not on the bus.
  usb: CameraUsb | null;
  // A wrist on the head's USB root port: which plugs to swap. The head, when its stream stopped in the last hour: how
  // often, and what to check. No state of its own.
  usb_advice: string | null;
}

export interface CameraUsb {
  path: string;
  device: number;
  speed: number;
  // vendor:product of each hub from the root port down.
  hubs: string[];
  // Its USB product id and device release (bcdDevice), which moves with its firmware.
  product?: string;
  release?: string;
  // The head only: how often in the last hour its stream stopped on a USB error and was brought back.
  stops?: number;
}

export interface CamerasReport {
  state: "ok" | "recovering" | "degraded" | "stuck";
  // The views of the robot's body only.
  cameras: Partial<Record<CameraView, CameraReport>>;
  updated_at: number;
  // Only the live report includes the camera service's clock exchange.
  clock?: { received_ms: number; sent_ms: number };
}

// The robot's last published report, from its Node's annotation; undefined when there is none to read.
export function publishedCameras(
  annotation: string | undefined,
): CamerasReport | undefined {
  return parseJSON<CamerasReport | undefined>(annotation, undefined);
}

// The console's status class it shows as (status-<tone>).
export type CameraTone = "online" | "pending" | "failed" | "stopped";

export interface CameraCell {
  view: CameraView;
  name: string;
  // Whether the robot's body has this camera; unknown (undefined) before the robot's first report.
  present?: boolean;
  badge: string;
  tone: CameraTone;
  age: string;
  // A frame can be asked for: the camera has sent one.
  frames: boolean;
  // A stuck camera's reason and diagnosis.
  note?: string;
  advice?: string;
}

export const cameraViewNames: Record<CameraView, ZhEn> = {
  head: ["头部", "Head"],
  torso: ["躯干", "Torso"],
  wrist_left: ["左腕", "Left wrist"],
  wrist_right: ["右腕", "Right wrist"],
};

// A stuck camera's reason (astribot/s1u/device/camera_recovery.py's NO_DEVICE, SUSPECT, NO_SERVICE, ALL_SILENT,
// MISWIRED, UNANSWERING), said as what the person sent to the robot does about it.
const stuckBadges: [reason: string, badge: ZhEn][] = [
  ["Orin 的 USB 上没有这路相机", ["USB 上找不到这路相机，请现场查线和接头", "Not on the USB: check its cable and connector"]],
  ["疑似硬件", ["复位后又停，疑似相机坏了，请现场检查", "Stops again after each reset: likely hardware"]],
  ["相机驱动重启不了", ["相机驱动连不上机器人，需整机重启", "Its driver cannot reach the robot: restart the robot"]],
  ["相机驱动重启后所有相机仍然没有画面", ["驱动重启后所有相机都没画面，需整机重启", "No camera sends after a driver restart: restart the robot"]],
  ["头部相机与", ["和头部相机插在同一个 USB 根口，请断电后对调插头", "On the head's USB port: power off and swap the plugs"]],
  ["相机在 USB", ["有连接但不应答，请断总电重上，再查线和接头", "Connected but silent: cut the main power, then check its cable"]],
];
const otherwiseStuck: ZhEn = ["需要断电或 USB 复位", "Needs a power cycle or USB reset"];

const cameraSilent = (camera: CameraReport) => camera.state === "stale" || camera.state === "absent";

// Recovery reached its last step (power cycle or USB reset) and the camera still sends nothing.
const cameraStuck = (camera: CameraReport) => camera.step === 3 && cameraSilent(camera);

function stuckBadge(camera: CameraReport, zh: boolean): string {
  const known = stuckBadges.find(([reason]) => camera.last_result?.startsWith(reason));
  return bilingual(zh)(...(known?.[1] ?? otherwiseStuck));
}

// A stuck camera that sends again is as its frames say: it leaves stuck once they have held for 5 minutes.
export function cameraBadge(camera: CameraReport, zh: boolean): { badge: string; tone: CameraTone } {
  const t = bilingual(zh);
  if (cameraStuck(camera)) return { badge: stuckBadge(camera, zh), tone: "failed" };
  const recovering = camera.step === 1 || camera.step === 2;
  if (cameraSilent(camera) && recovering)
    return { badge: t(`恢复中 第 ${camera.step} 步`, `Recovering, step ${camera.step}`), tone: "pending" };
  if (cameraSilent(camera)) return { badge: t("无画面", "No frames"), tone: "failed" };
  if (camera.state === "slow") return { badge: t("帧率低", "Low frame rate"), tone: "pending" };
  return { badge: t("正常", "OK"), tone: "online" };
}

export function cameraAge(
  seconds: number | null | undefined,
  zh: boolean,
): string {
  if (seconds == null) return "—";
  // Under ten seconds a tenth still tells a live camera from a stuck one.
  if (seconds < 10) return bilingual(zh)(`${seconds.toFixed(1)} 秒前`, `${seconds.toFixed(1)}s ago`);
  return formatAgo(Math.round(seconds), zh);
}

// The guest card's four cells. The station list often has no camera report; that is not a camera that never
// sent a frame, so a bound robot still has a JPEG to ask for. A view the report says is missing, or that has
// not sent a frame, stays dark. While the guest is not asking, nothing is requested.
export function guestSnapshotCells(
  report: CamerasReport | undefined,
  zh: boolean,
  ask: boolean,
): CameraCell[] {
  return cameraCells(report, zh, Boolean(report)).map((cell) => ({
    ...cell,
    frames: ask && (report ? cell.frames : true),
  }));
}

// The wall's four cells, in its order, as the live report says them. While the report cannot be read (live false),
// each view of the last published one says so, with no state of its own.
export function cameraCells(
  report: CamerasReport | undefined,
  zh: boolean,
  live = true,
): CameraCell[] {
  return CAMERA_VIEWS.map((view) => cameraCell(view, report, zh, live));
}

function cameraCell(view: CameraView, report: CamerasReport | undefined, zh: boolean, live: boolean): CameraCell {
  const t = bilingual(zh);
  const dark = { view, name: t(...cameraViewNames[view]), tone: "stopped" as const, age: "—", frames: false };
  const unread = t("读不到实时状态", "Live state unavailable");
  if (!report) return { ...dark, badge: live ? t("等待相机状态", "Waiting for the cameras") : unread };
  const camera = report.cameras[view];
  if (!camera) return { ...dark, present: false, badge: t("该本体没有这路相机", "This body has no such camera") };
  if (!live) return { ...dark, present: true, badge: unread };
  return {
    ...dark,
    present: true,
    ...cameraBadge(camera, zh),
    age: cameraAge(camera.age_seconds, zh),
    frames: camera.state !== "absent",
    note: cameraStuck(camera) ? [camera.last_result, camera.diagnosis].filter(Boolean).join("；") : undefined,
    advice: camera.usb_advice ?? undefined,
  };
}

// How a page fetches camera frames and reports. The console uses its own session; the guest operator page passes
// a client that only lets through the requests its role is allowed.
export type CameraMediaClient = {
  request: (path: string, init?: RequestInit) => Promise<Response>;
  requestJson: <T>(path: string, init?: RequestInit) => Promise<T>;
};

// A node's camera report, and what is under it. nodeUID pins a request to the node the page listed, so a node replaced
// under the same name is not shown instead.
const nodeCamerasPath = (node: string) => `/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/cameras`;

export function camerasPath(node: string, namespace: string, nodeUID?: string): string {
  return withQuery(nodeCamerasPath(node), { namespace, node_uid: nodeUID });
}

// A view's newest JPEG (its age in the header X-Age-Seconds; 404 the body has no such view, 503 no frame yet).
export function cameraFramePath(
  node: string,
  namespace: string,
  view: CameraView,
  nodeUID?: string,
): string {
  return withQuery(`${nodeCamerasPath(node)}/${view}.jpg`, { namespace, node_uid: nodeUID });
}

// The preview rates a camera can be streamed at, slowest first. A robot wall with several cards starts every
// card at the lowest rate so that it does not ask the camera service for high frame rates by default.
export const CAMERA_FPS_OPTIONS = [5, 10, 15, 30] as const;
export type CameraFps = (typeof CAMERA_FPS_OPTIONS)[number];
export const DEFAULT_CAMERA_FPS: CameraFps = CAMERA_FPS_OPTIONS[0];

export function cameraStreamPath(
  node: string,
  namespace: string,
  view: CameraView,
  fps: number,
  nodeUID?: string,
): string {
  return withQuery(`${nodeCamerasPath(node)}/${view}/stream`, { namespace, fps, node_uid: nodeUID });
}

export function readCameraAge(header: string | null): number | undefined {
  if (!header?.trim()) return undefined;
  const seconds = Number(header);
  return Number.isFinite(seconds) && seconds >= 0 ? seconds : undefined;
}

export function formatCameraMilliseconds(ms: number | undefined): string {
  if (ms === undefined) return "—";
  return ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(1)} s`;
}

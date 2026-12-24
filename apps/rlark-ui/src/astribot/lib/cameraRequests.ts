// How a page asks for a robot's camera report, stills and streams.
import { withQuery } from "../../api.js";
import type { CameraView } from "./cameras.js";

// The console uses its own session; the guest operator page passes a client that only lets through the requests its role
// is allowed.
export type CameraMediaClient = {
  request: (path: string, init?: RequestInit) => Promise<Response>;
  requestJson: <T>(path: string, init?: RequestInit) => Promise<T>;
};

// The preview rates a camera can be streamed at, slowest first. A robot wall with several cards starts every
// card at the lowest rate so that it does not ask the camera service for high frame rates by default.
export const CAMERA_FPS_OPTIONS = [5, 10, 15, 30] as const;
export type CameraFps = (typeof CAMERA_FPS_OPTIONS)[number];
export const DEFAULT_CAMERA_FPS: CameraFps = CAMERA_FPS_OPTIONS[0];

// A node's camera report, and what is under it. nodeUID pins a request to the node the page listed, so a node replaced
// under the same name is not shown instead.
const nodeCamerasPath = (node: string) => `/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/cameras`;

export const camerasPath = (node: string, namespace: string, nodeUID?: string) =>
  withQuery(nodeCamerasPath(node), { namespace, node_uid: nodeUID });

// A view's newest JPEG (its age in the header X-Age-Seconds; 404 the body has no such view, 503 no frame yet).
export const cameraFramePath = (node: string, namespace: string, view: CameraView, nodeUID?: string) =>
  withQuery(`${nodeCamerasPath(node)}/${view}.jpg`, { namespace, node_uid: nodeUID });

export const cameraStreamPath = (node: string, namespace: string, view: CameraView, fps: number, nodeUID?: string) =>
  withQuery(`${nodeCamerasPath(node)}/${view}/stream`, { namespace, fps, node_uid: nodeUID });

export function readCameraAge(header: string | null): number | undefined {
  const seconds = Number.parseFloat(header ?? "");
  return seconds >= 0 ? seconds : undefined;
}

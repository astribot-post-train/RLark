// How a page asks for a robot's camera report, stills and video.
import { withQuery } from "../../api.js";
import type { CameraView } from "./cameras.js";

// The console uses its own session; the guest operator page passes a client that only lets through the requests its role
// is allowed.
export type CameraMediaClient = {
  request: (path: string, init?: RequestInit) => Promise<Response>;
};

// A node's camera report, and what is under it. nodeUID pins a request to the node the page listed, so a node replaced
// under the same name is not shown instead.
const nodeCamerasPath = (node: string) => `/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/cameras`;

export const camerasPath = (node: string, namespace: string, nodeUID?: string) =>
  withQuery(nodeCamerasPath(node), { namespace, node_uid: nodeUID });

// A view's newest JPEG (its age in the header X-Age-Seconds; 404 the body has no such view, 503 no frame yet).
export const cameraFramePath = (node: string, namespace: string, view: CameraView, nodeUID?: string) =>
  withQuery(`${nodeCamerasPath(node)}/${view}.jpg`, { namespace, node_uid: nodeUID });

// What a video shows: one camera, or the robot's four in one 2 x 2 picture in the order of CAMERA_VIEWS (small only).
export type VideoView = CameraView | "wall";
// small 640x360 at 10 frames a second, hd 1280x720 at 15. Outside the office the relay gives small whatever is asked.
export type CameraQuality = "small" | "hd";

// A view's video. The relay tells RLark's cameras from Fleet's by the prefix, so it is there inside the office too.
export const cameraVideoPath = (node: string, namespace: string, view: VideoView, quality: CameraQuality) =>
  withQuery(`/rlark${nodeCamerasPath(node)}/${view}/video`, { namespace, quality });

import {
  DEFAULT_CAMERA_FPS,
  isCameraFps,
  type CameraFps,
} from "./cameras.js";

// What one viewer may open at once (Gateway --camera-max-live-streams-per-user).
export const CAMERA_STREAMS_PER_VIEWER = 12;

export const LIVE_STREAM_CHOICES = [1, 3, 6, 9, 12, "all"] as const;
export type LiveStreamChoice = (typeof LIVE_STREAM_CHOICES)[number];

const LIVE_STREAMS_KEY = "rlark.stations.liveStreams";
const FPS_KEY = "rlark.stations.cameraFps";

// How many robots stream at once; "all" is every robot on the page, as far as the Gateway lets one viewer.
export function liveStreamLimit(
  choice: LiveStreamChoice,
  robotsOnPage: number,
): number {
  return choice === "all"
    ? Math.min(Math.max(robotsOnPage, 1), CAMERA_STREAMS_PER_VIEWER)
    : choice;
}

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}

function save(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // The choice still applies to the open page.
  }
}

export function savedLiveStreamChoice(): LiveStreamChoice {
  const saved = read(LIVE_STREAMS_KEY);
  return LIVE_STREAM_CHOICES.find((choice) => String(choice) === saved) ?? 3;
}

export function saveLiveStreamChoice(choice: LiveStreamChoice) {
  save(LIVE_STREAMS_KEY, String(choice));
}

export function savedCameraFps(): CameraFps {
  const saved = Number(read(FPS_KEY));
  return isCameraFps(saved) ? saved : DEFAULT_CAMERA_FPS;
}

export function saveCameraFps(fps: CameraFps) {
  save(FPS_KEY, String(fps));
}

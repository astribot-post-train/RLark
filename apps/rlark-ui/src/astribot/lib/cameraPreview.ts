import { readCameraAge, type CameraMediaClient } from "./cameras.js";
import { cameraFrames } from "./cameraStream.js";

const STILL_TIMEOUT_MS = 4000;
// The stream this one takes over from needs this long to end at the Gateway.
const HANDOVER_MS = 100;
const RECONNECT_MS = 1500;
const RECONNECT_WITHOUT_FRAME_MS = 5000;

// A still frame: its object URL, its age in seconds when it came, how long it took and when it came.
export type CameraSnapshot = {
  url: string;
  age?: number;
  fetchMs: number;
  receivedAt: number;
};

// A frame's times: its capture on the robot's clock, the camera's reported age, the fetch and the arrival.
export type FrameTimes = {
  capturedAtMs?: number;
  ageSeconds?: number;
  fetchMs: number;
  receivedAt: number;
};

// One still frame; undefined when the signal ended while it was on its way.
export async function fetchCameraSnapshot(
  load: CameraMediaClient["request"],
  framePath: string,
  signal: AbortSignal,
): Promise<CameraSnapshot | undefined> {
  const started = performance.now();
  const response = await load(framePath, {
    signal: AbortSignal.any([signal, AbortSignal.timeout(STILL_TIMEOUT_MS)]),
  });
  const blob = await response.blob();
  if (signal.aborted) return undefined;
  const receivedAt = performance.now();
  return {
    url: URL.createObjectURL(blob),
    age: readCameraAge(response.headers.get("X-Age-Seconds")),
    fetchMs: receivedAt - started,
    receivedAt,
  };
}

// A camera's live picture: its MJPEG stream, connected again whenever it ends. While it has given no frame a still
// stands in, and while the tab is hidden nothing is asked for. Returns what ends it.
export function openCameraPreview({
  streamPath,
  framePath,
  load,
  onStill,
  onFrame,
  onDisconnected,
  onHidden,
}: {
  streamPath: string;
  framePath: string;
  load: CameraMediaClient["request"];
  onStill: (url: string, times: FrameTimes) => void;
  onFrame: (url: string, times: FrameTimes) => void;
  // refusal is why the Gateway refused the stream, "" when it did not.
  onDisconnected: (refusal: string) => void;
  onHidden: () => void;
}): () => void {
  let connection: AbortController | undefined;
  let still: AbortController | undefined;
  let retry = 0;
  let hasFrame = false;
  let refusal = "";

  const fetchStill = async () => {
    if (document.hidden || still || connection) return;
    const controller = new AbortController();
    still = controller;
    try {
      const shot = await fetchCameraSnapshot(load, framePath, controller.signal);
      if (shot) onStill(shot.url, { ageSeconds: shot.age, fetchMs: shot.fetchMs, receivedAt: shot.receivedAt });
    } catch {
      // The stream keeps retrying; a still frame is only the fallback when it cannot.
    } finally {
      if (still === controller) still = undefined;
    }
  };

  const readFrames = async (signal: AbortSignal) => {
    const started = performance.now();
    let fetchMs: number | undefined;
    for await (const { jpeg, capturedAtMs, ageSeconds } of cameraFrames(streamPath, signal)) {
      if (signal.aborted) return;
      const receivedAt = performance.now();
      fetchMs ??= receivedAt - started;
      hasFrame = true;
      const url = URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" }));
      onFrame(url, { capturedAtMs, ageSeconds, fetchMs, receivedAt });
    }
  };

  const connect = async () => {
    if (document.hidden || connection) return;
    const controller = new AbortController();
    connection = controller;
    refusal = "";
    try {
      await readFrames(controller.signal);
    } catch (error) {
      refusal = (error as Error).message;
    }
    controller.abort();
    if (connection !== controller) return;
    connection = undefined;
    onDisconnected(refusal);
    if (document.hidden) return;
    if (!hasFrame) void fetchStill();
    retry = window.setTimeout(() => void connect(), hasFrame ? RECONNECT_MS : RECONNECT_WITHOUT_FRAME_MS);
  };

  const disconnect = () => {
    window.clearTimeout(retry);
    connection?.abort();
    connection = undefined;
    still?.abort();
    still = undefined;
    onDisconnected(refusal);
  };
  const visibility = () => {
    if (!document.hidden) {
      void connect();
      return;
    }
    disconnect();
    onHidden();
  };

  document.addEventListener("visibilitychange", visibility);
  retry = window.setTimeout(() => void connect(), HANDOVER_MS);
  return () => {
    document.removeEventListener("visibilitychange", visibility);
    disconnect();
  };
}

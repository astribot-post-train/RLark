import { readCameraAge, type CameraMediaClient } from "./cameras.js";
import { cameraFrames, type CameraFrame } from "./cameraStream.js";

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

// Plays a camera's stream until stopped: connected again retryMs() after it ends, and closed while the tab is hidden.
// Returns what stops it.
function playCameraStream(
  path: string,
  {
    onConnecting,
    onFrame,
    onDisconnected,
    onHidden,
    retryMs,
  }: {
    onConnecting: () => void;
    onFrame: (frame: CameraFrame) => void;
    // The stream ended by itself; refusal is why the Gateway refused it, "" when it did not.
    onDisconnected: (refusal: string) => void;
    onHidden: () => void;
    retryMs: () => number;
  },
): () => void {
  let connection: AbortController | undefined;
  let retry = 0;

  const connect = async () => {
    if (document.hidden || connection) return;
    const controller = new AbortController();
    const { signal } = controller;
    connection = controller;
    let refusal = "";
    onConnecting();
    try {
      for await (const frame of cameraFrames(path, signal)) {
        if (signal.aborted) break;
        onFrame(frame);
      }
    } catch (error) {
      refusal = (error as Error).message;
    }
    controller.abort();
    if (connection !== controller) return;
    connection = undefined;
    onDisconnected(refusal);
    if (!document.hidden) retry = window.setTimeout(() => void connect(), retryMs());
  };
  const disconnect = () => {
    window.clearTimeout(retry);
    connection?.abort();
    connection = undefined;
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

// A camera's live picture: its frame stream, connected again whenever it ends. While it has given no frame a still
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
  let still: AbortController | undefined;
  let hasFrame = false;
  let refusal = "";
  let started = 0;
  let fetchMs: number | undefined;

  const fetchStill = async () => {
    if (still) return;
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
  const disconnected = () => {
    still?.abort();
    still = undefined;
    onDisconnected(refusal);
  };

  const stopStream = playCameraStream(streamPath, {
    onConnecting: () => {
      refusal = "";
      started = performance.now();
      fetchMs = undefined;
    },
    onFrame: ({ jpeg, capturedAtMs, ageSeconds }) => {
      const receivedAt = performance.now();
      fetchMs ??= receivedAt - started;
      hasFrame = true;
      const url = URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" }));
      onFrame(url, { capturedAtMs, ageSeconds, fetchMs, receivedAt });
    },
    onDisconnected: (reason) => {
      refusal = reason;
      onDisconnected(refusal);
      if (!hasFrame && !document.hidden) void fetchStill();
    },
    onHidden: () => {
      disconnected();
      onHidden();
    },
    retryMs: () => (hasFrame ? RECONNECT_MS : RECONNECT_WITHOUT_FRAME_MS),
  });
  return () => {
    stopStream();
    disconnected();
  };
}

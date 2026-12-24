import { readCameraAge, type CameraMediaClient } from "./cameraRequests.js";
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

// A streamed frame: its object URL, the receiver's to revoke, and its times, where fetchMs is what the connection took to
// give its first frame.
type OnFrame = (url: string, times: FrameTimes) => void;

// Plays one connection until it ends. Gives why the Gateway refused it, "" when it did not.
async function playFrames(path: string, signal: AbortSignal, onFrame: OnFrame): Promise<string> {
  const started = performance.now();
  let fetchMs: number | undefined;
  try {
    for await (const { jpeg, capturedAtMs, ageSeconds } of cameraFrames(path, signal)) {
      if (signal.aborted) break;
      const receivedAt = performance.now();
      fetchMs ??= receivedAt - started;
      onFrame(URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" })), { capturedAtMs, ageSeconds, fetchMs, receivedAt });
    }
    return "";
  } catch (error) {
    return (error as Error).message;
  }
}

// Plays a camera's stream until stopped: connected again retryMs() after it ends, and closed while the tab is hidden.
// Returns what stops it.
export function playCameraStream(
  path: string,
  {
    onFrame,
    onDisconnected,
    onStopped,
    onHidden,
    retryMs = () => RECONNECT_MS,
  }: {
    onFrame: OnFrame;
    // The stream ended by itself.
    onDisconnected: (refusal: string) => void;
    // It was stopped or hidden, perhaps between two connections: refusal is then that of the last one.
    onStopped: (refusal: string) => void;
    onHidden: () => void;
    retryMs?: () => number;
  },
): () => void {
  let connection: AbortController | undefined;
  let retry = 0;
  let refusal = "";

  const connect = async () => {
    if (document.hidden || connection) return;
    const controller = new AbortController();
    connection = controller;
    refusal = "";
    const reason = await playFrames(path, controller.signal, onFrame);
    controller.abort();
    if (connection !== controller) return;
    refusal = reason;
    connection = undefined;
    onDisconnected(refusal);
    if (!document.hidden) retry = window.setTimeout(() => void connect(), retryMs());
  };
  const disconnect = () => {
    window.clearTimeout(retry);
    connection?.abort();
    connection = undefined;
    onStopped(refusal);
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

// The still that stands in for the stream, fetched one at a time.
function standInStill(
  load: CameraMediaClient["request"],
  framePath: string,
  onStill: (url: string, times: FrameTimes) => void,
) {
  let fetching: AbortController | undefined;
  const fetchOne = async () => {
    if (fetching) return;
    const controller = new AbortController();
    fetching = controller;
    try {
      const shot = await fetchCameraSnapshot(load, framePath, controller.signal);
      if (shot) onStill(shot.url, { ageSeconds: shot.age, fetchMs: shot.fetchMs, receivedAt: shot.receivedAt });
    } catch {
      // The stream keeps retrying; a still frame is only the fallback when it cannot.
    } finally {
      if (fetching === controller) fetching = undefined;
    }
  };
  const abort = () => {
    fetching?.abort();
    fetching = undefined;
  };
  return { fetch: fetchOne, abort };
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
  onStill: OnFrame;
  onFrame: OnFrame;
  // refusal is why the Gateway refused the stream, "" when it did not.
  onDisconnected: (refusal: string) => void;
  onHidden: () => void;
}): () => void {
  const still = standInStill(load, framePath, onStill);
  let hasFrame = false;
  return playCameraStream(streamPath, {
    onFrame: (url, times) => {
      hasFrame = true;
      onFrame(url, times);
    },
    onDisconnected: (refusal) => {
      onDisconnected(refusal);
      if (!hasFrame && !document.hidden) void still.fetch();
    },
    onStopped: (refusal) => {
      still.abort();
      onDisconnected(refusal);
    },
    onHidden,
    retryMs: () => (hasFrame ? RECONNECT_MS : RECONNECT_WITHOUT_FRAME_MS),
  });
}

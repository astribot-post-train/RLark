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

export interface CameraPreviewOptions {
  streamPath: string;
  framePath: string;
  load: CameraMediaClient["request"];
  onStill: (url: string, times: FrameTimes) => void;
  onFrame: (url: string, times: FrameTimes) => void;
  // refusal is why the Gateway refused the stream, "" when it did not.
  onDisconnected: (refusal: string) => void;
  onHidden: () => void;
}

// A camera's live picture: its MJPEG stream, connected again whenever it ends. While it has given no frame a still
// stands in, and while the tab is hidden nothing is asked for.
export class CameraPreview {
  private connection: AbortController | undefined;
  private still: AbortController | undefined;
  private retryTimer = 0;
  private hasFrame = false;
  private refusal = "";

  constructor(private readonly options: CameraPreviewOptions) {
    document.addEventListener("visibilitychange", this.handleVisibilityChange);
    this.connectAfter(HANDOVER_MS);
  }

  close() {
    document.removeEventListener("visibilitychange", this.handleVisibilityChange);
    this.disconnect();
  }

  private readonly handleVisibilityChange = () => {
    if (!document.hidden) {
      void this.connect();
      return;
    }
    this.disconnect();
    this.options.onHidden();
  };

  private connectAfter(delayMs: number) {
    this.retryTimer = window.setTimeout(() => void this.connect(), delayMs);
  }

  private async connect() {
    if (document.hidden || this.connection) return;
    const controller = new AbortController();
    this.connection = controller;
    this.refusal = "";
    try {
      await this.readFrames(controller.signal);
    } catch (error) {
      this.refusal = (error as Error).message;
    }
    controller.abort();
    // disconnect ended this one, and may have been followed by another.
    if (this.connection !== controller) return;
    this.connection = undefined;
    this.options.onDisconnected(this.refusal);
    if (document.hidden) return;
    if (!this.hasFrame) void this.fetchStill();
    this.connectAfter(this.hasFrame ? RECONNECT_MS : RECONNECT_WITHOUT_FRAME_MS);
  }

  private async readFrames(signal: AbortSignal) {
    const started = performance.now();
    let fetchMs: number | undefined;
    for await (const { jpeg, capturedAtMs, ageSeconds } of cameraFrames(this.options.streamPath, signal)) {
      if (signal.aborted) return;
      const receivedAt = performance.now();
      fetchMs ??= receivedAt - started;
      this.hasFrame = true;
      const url = URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" }));
      this.options.onFrame(url, { capturedAtMs, ageSeconds, fetchMs, receivedAt });
    }
  }

  private async fetchStill() {
    if (this.still) return;
    const controller = new AbortController();
    this.still = controller;
    const { load, framePath, onStill } = this.options;
    try {
      const shot = await fetchCameraSnapshot(load, framePath, controller.signal);
      if (shot) onStill(shot.url, { ageSeconds: shot.age, fetchMs: shot.fetchMs, receivedAt: shot.receivedAt });
    } catch {
      // The stream keeps retrying; a still frame is only the fallback when it cannot.
    } finally {
      if (this.still === controller) this.still = undefined;
    }
  }

  private disconnect() {
    window.clearTimeout(this.retryTimer);
    this.connection?.abort();
    this.connection = undefined;
    this.still?.abort();
    this.still = undefined;
    this.options.onDisconnected(this.refusal);
  }
}

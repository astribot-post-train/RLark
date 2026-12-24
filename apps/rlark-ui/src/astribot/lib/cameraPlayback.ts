import { cameraMediaScheduler } from "./cameraMediaScheduler.js";
import { fetchCameraSnapshot } from "./cameraPreview.js";
import type { CameraMediaClient } from "./cameras.js";
import { cameraFrames, type CameraFrame } from "./cameraStream.js";

type StreamEvents = {
  onFrame: (frame: CameraFrame) => void;
  // The different frames per second, once a second from the first frame on.
  onRate: (fps: number) => void;
  // The stream ended, with the reason it gave; it is opened again by itself.
  onLost: (reason: string) => void;
  onHidden: () => void;
};

// Plays the stream until stopped: opened again 1.5 s after it ends, and closed while the page is hidden.
export function playCameraStream(path: string, { onFrame, onRate, onLost, onHidden }: StreamEvents) {
  let connection: AbortController | undefined;
  let retry = 0;
  let sample = 0;

  const connect = async () => {
    if (document.hidden || connection) return;
    const controller = new AbortController();
    connection = controller;
    let distinct = 0;
    let measuredAt = 0;
    let reason = "";
    sample = window.setInterval(() => {
      if (!measuredAt) return;
      const now = performance.now();
      onRate((distinct * 1000) / (now - measuredAt));
      distinct = 0;
      measuredAt = now;
    }, 1000);
    try {
      for await (const frame of cameraFrames(path, controller.signal)) {
        if (connection !== controller || controller.signal.aborted) break;
        if (measuredAt) distinct++;
        else measuredAt = performance.now();
        onFrame(frame);
      }
    } catch (error) {
      reason = (error as Error).message;
    } finally {
      controller.abort();
      if (connection === controller) {
        window.clearInterval(sample);
        connection = undefined;
        onLost(reason);
        if (!document.hidden) retry = window.setTimeout(() => void connect(), 1500);
      }
    }
  };
  const disconnect = () => {
    window.clearTimeout(retry);
    window.clearInterval(sample);
    const active = connection;
    connection = undefined;
    active?.abort();
  };
  const visibility = () => {
    if (!document.hidden) return void connect();
    disconnect();
    onHidden();
  };

  document.addEventListener("visibilitychange", visibility);
  // Give the background stream time to close before opening the dialog stream.
  retry = window.setTimeout(() => void connect(), 100);
  return () => {
    document.removeEventListener("visibilitychange", visibility);
    disconnect();
  };
}

// Asks for one still frame after another until stopped. A failed one keeps the last picture.
export function pollCameraStills(
  load: CameraMediaClient["request"],
  framePath: string,
  onStill: (url: string) => void,
) {
  const closing = new AbortController();
  let timer = 0;
  const ask = async () => {
    try {
      const still = await fetchCameraSnapshot(load, framePath, closing.signal);
      if (still) onStill(still.url);
    } catch {
      // The next one is asked for all the same.
    }
    if (!closing.signal.aborted) {
      timer = window.setTimeout(() => void ask(), cameraMediaScheduler.nextSnapshotDelayMs());
    }
  };
  timer = window.setTimeout(() => void ask(), cameraMediaScheduler.nextSnapshotDelayMs(1800, 300));
  return () => {
    closing.abort();
    window.clearTimeout(timer);
  };
}

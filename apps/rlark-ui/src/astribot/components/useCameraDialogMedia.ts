import { useEffect, useRef, useState, type RefObject } from "react";
import { cameraDisplayLatency, type CameraClock } from "../lib/cameraLatency";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import {
  cameraFramePath,
  cameraStreamPath,
  type CameraFps,
  type CameraMediaClient,
  type CameraView,
} from "../lib/cameras";
import { cameraFrames, type CameraFrame } from "../lib/cameraStream";

export type PreviewShot = { url: string; capturedAtMs?: number };

type StreamEvents = {
  onFrame: (frame: CameraFrame) => void;
  // The different frames per second, once a second from the first frame on.
  onRate: (fps: number) => void;
  // The stream ended, with the reason it gave; it is opened again by itself.
  onLost: (reason: string) => void;
  onHidden: () => void;
};

// Plays the stream until stopped: opened again 1.5 s after it ends, and closed while the page is hidden.
function playCameraStream(path: string, { onFrame, onRate, onLost, onHidden }: StreamEvents) {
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
function pollCameraStills(fetchStill: (signal: AbortSignal) => Promise<Blob>, onStill: (still: Blob) => void) {
  const closing = new AbortController();
  let timer = 0;
  const ask = async () => {
    try {
      const still = await fetchStill(AbortSignal.any([closing.signal, AbortSignal.timeout(4000)]));
      if (!closing.signal.aborted) onStill(still);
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

type DialogMediaOptions = {
  node: string;
  namespace: string;
  view: CameraView;
  fps: CameraFps;
  nodeUID?: string;
  fetchable: boolean;
  requestMjpeg: boolean;
  liveGranted: boolean;
  wantsStills: boolean;
  load: CameraMediaClient["request"];
  cameraClock: RefObject<CameraClock | undefined>;
};

// The dialog's picture and what its footer says of it: the MJPEG stream's measured rate and latency, or still frames.
export function useCameraDialogMedia({
  node,
  namespace,
  view,
  fps,
  nodeUID,
  fetchable,
  requestMjpeg,
  liveGranted,
  wantsStills,
  load,
  cameraClock,
}: DialogMediaOptions) {
  const [frame, setFrame] = useState<PreviewShot>();
  const [actualFps, setActualFps] = useState<number | null>(null);
  const [latency, setLatency] = useState<ReturnType<typeof cameraDisplayLatency>>();
  const [reconnecting, setReconnecting] = useState(false);
  const [refusal, setRefusal] = useState("");
  const paint = useRef(0);

  useEffect(() => {
    const clearMeasures = () => {
      setActualFps(null);
      setLatency(undefined);
    };
    setFrame(undefined);
    clearMeasures();
    setReconnecting(false);
    if (!fetchable || !liveGranted || !requestMjpeg) return;
    let url = "";
    let previousUrl = "";
    const stop = playCameraStream(cameraStreamPath(node, namespace, view, fps, nodeUID), {
      onFrame: ({ jpeg, capturedAtMs }) => {
        setReconnecting(false);
        // Keep the last URL alive while the browser decodes the replacement.
        if (previousUrl) URL.revokeObjectURL(previousUrl);
        previousUrl = url;
        url = URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" }));
        setFrame({ url, capturedAtMs });
      },
      onRate: (rate) => {
        setActualFps(rate);
        setLatency((value) => (value && performance.now() - value.displayAt < 2000 ? value : undefined));
      },
      onLost: (reason) => {
        clearMeasures();
        setReconnecting(true);
        setRefusal(reason);
      },
      onHidden: () => {
        window.cancelAnimationFrame(paint.current);
        clearMeasures();
      },
    });
    return () => {
      stop();
      window.cancelAnimationFrame(paint.current);
      if (url) URL.revokeObjectURL(url);
      if (previousUrl) URL.revokeObjectURL(previousUrl);
    };
  }, [node, namespace, view, fetchable, fps, liveGranted, requestMjpeg, nodeUID]);

  useEffect(() => {
    if (!wantsStills) return;
    let url = "";
    const stop = pollCameraStills(
      async (signal) => (await load(cameraFramePath(node, namespace, view, nodeUID), { signal })).blob(),
      (still) => {
        if (url) URL.revokeObjectURL(url);
        url = URL.createObjectURL(still);
        setFrame({ url });
        setReconnecting(false);
      },
    );
    return () => {
      stop();
      if (url) URL.revokeObjectURL(url);
    };
  }, [wantsStills, node, namespace, view, nodeUID, load]);

  const measurePaint = (image: HTMLImageElement, shown: PreviewShot) => {
    window.cancelAnimationFrame(paint.current);
    paint.current = window.requestAnimationFrame(() => {
      if (document.hidden || !image.isConnected || image.currentSrc !== shown.url) return;
      setLatency(cameraDisplayLatency(shown.capturedAtMs, performance.now(), cameraClock.current));
    });
  };

  return { frame, actualFps, latency, reconnecting, refusal, measurePaint };
}

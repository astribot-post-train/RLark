import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import { cameraDisplayLatency, type CameraClock } from "../lib/cameraLatency";
import { nextSnapshotDelayMs } from "../lib/cameraMediaScheduler";
import { fetchCameraSnapshot, playCameraStream } from "../lib/cameraPreview";
import { cameraFramePath, cameraStreamPath, type CameraFps, type CameraMediaClient } from "../lib/cameraRequests";
import type { CameraView } from "../lib/cameras";
import { frameRate, frameURLs } from "../lib/liveFrames";
import { pollSnapshots } from "./useCameraSnapshots";

export type PreviewShot = { url: string; capturedAtMs?: number };

type DialogCamera = { node: string; namespace: string; view: CameraView; nodeUID?: string };

// Where the stream and the still frames both put their picture.
type Picture = {
  setFrame: (frame?: PreviewShot) => void;
  setReconnecting: (reconnecting: boolean) => void;
};

// The stream's measured rate, and the latency of the frame last painted.
function useStreamMeasures(cameraClock: RefObject<CameraClock | undefined>) {
  const [actualFps, setActualFps] = useState<number | null>(null);
  const [latency, setLatency] = useState<ReturnType<typeof cameraDisplayLatency>>();
  const paint = useRef(0);

  const clear = useCallback(() => {
    window.cancelAnimationFrame(paint.current);
    setActualFps(null);
    setLatency(undefined);
  }, []);
  const measureRate = useCallback((rate: number) => {
    setActualFps(rate);
    setLatency((value) => (value && performance.now() - value.displayAt < 2000 ? value : undefined));
  }, []);
  const measurePaint = (image: HTMLImageElement, shown: PreviewShot) => {
    window.cancelAnimationFrame(paint.current);
    paint.current = window.requestAnimationFrame(() => {
      if (document.hidden || !image.isConnected || image.currentSrc !== shown.url) return;
      setLatency(cameraDisplayLatency(shown.capturedAtMs, performance.now(), cameraClock.current));
    });
  };
  return { actualFps, latency, clear, measureRate, measurePaint };
}

// Plays the MJPEG stream while streaming, and returns the reason it last ended with.
function useDialogStream(
  { node, namespace, view, nodeUID }: DialogCamera,
  fps: CameraFps,
  streaming: boolean,
  { setFrame, setReconnecting }: Picture,
  { clear, measureRate }: ReturnType<typeof useStreamMeasures>,
) {
  const [refusal, setRefusal] = useState("");
  useEffect(() => {
    setFrame(undefined);
    clear();
    setReconnecting(false);
    if (!streaming) return;
    const urls = frameURLs();
    const rate = frameRate();
    const stop = playCameraStream(cameraStreamPath(node, namespace, view, fps, nodeUID), {
      onFrame: (url, { capturedAtMs, receivedAt }) => {
        rate.count(receivedAt);
        setReconnecting(false);
        urls.show(url);
        setFrame({ url, capturedAtMs });
      },
      onDisconnected: (reason) => {
        rate.reset();
        clear();
        setReconnecting(true);
        setRefusal(reason);
      },
      onStopped: rate.reset,
      onHidden: clear,
    });
    const tick = window.setInterval(() => {
      const measured = rate.take();
      if (measured !== null) measureRate(measured);
    }, 1000);
    return () => {
      stop();
      window.clearInterval(tick);
      URL.revokeObjectURL(urls.release());
    };
  }, [node, namespace, view, nodeUID, fps, streaming, setFrame, setReconnecting, clear, measureRate]);
  return refusal;
}

// Shows one still frame after another while wanted.
function useDialogStills(
  { node, namespace, view, nodeUID }: DialogCamera,
  wanted: boolean,
  load: CameraMediaClient["request"],
  { setFrame, setReconnecting }: Picture,
) {
  useEffect(() => {
    if (!wanted) return;
    const urls = frameURLs();
    const stop = pollSnapshots(
      [view],
      nextSnapshotDelayMs(1800, 300),
      (_view, signal) => fetchCameraSnapshot(load, cameraFramePath(node, namespace, view, nodeUID), signal),
      (_view, { url }) => {
        urls.show(url);
        setFrame({ url });
        setReconnecting(false);
      },
    );
    return () => {
      stop();
      URL.revokeObjectURL(urls.release());
    };
  }, [node, namespace, view, nodeUID, wanted, load, setFrame, setReconnecting]);
}

// The dialog's picture and what its footer says of it: the MJPEG stream's measured rate and latency, or still frames.
export function useCameraDialogMedia(
  camera: DialogCamera,
  {
    fps,
    streaming,
    wantsStills,
    load,
    cameraClock,
  }: {
    fps: CameraFps;
    streaming: boolean;
    wantsStills: boolean;
    load: CameraMediaClient["request"];
    cameraClock: RefObject<CameraClock | undefined>;
  },
) {
  const [frame, setFrame] = useState<PreviewShot>();
  const [reconnecting, setReconnecting] = useState(false);
  const picture = { setFrame, setReconnecting };
  const measures = useStreamMeasures(cameraClock);
  const refusal = useDialogStream(camera, fps, streaming, picture, measures);
  useDialogStills(camera, wantsStills, load, picture);
  const { actualFps, latency, measurePaint } = measures;
  return { frame, actualFps, latency, reconnecting, refusal, measurePaint };
}

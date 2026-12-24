import { useEffect, useRef, useState, type RefObject } from "react";
import { cameraDisplayLatency, type CameraClock } from "../lib/cameraLatency";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import { fetchCameraSnapshot, playCameraStream } from "../lib/cameraPreview";
import {
  cameraFramePath,
  cameraStreamPath,
  type CameraFps,
  type CameraMediaClient,
  type CameraView,
} from "../lib/cameras";
import { frameRate, frameURLs } from "../lib/liveFrames";
import { pollSnapshots } from "./useCameraSnapshots";

export type PreviewShot = { url: string; capturedAtMs?: number };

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
        clearMeasures();
        setReconnecting(true);
        setRefusal(reason);
      },
      onStopped: rate.reset,
      onHidden: () => {
        window.cancelAnimationFrame(paint.current);
        clearMeasures();
      },
    });
    const tick = window.setInterval(() => {
      const measured = rate.take();
      if (measured === null) return;
      setActualFps(measured);
      setLatency((value) => (value && performance.now() - value.displayAt < 2000 ? value : undefined));
    }, 1000);
    return () => {
      stop();
      window.clearInterval(tick);
      window.cancelAnimationFrame(paint.current);
      URL.revokeObjectURL(urls.release());
    };
  }, [node, namespace, view, fetchable, fps, liveGranted, requestMjpeg, nodeUID]);

  useEffect(() => {
    if (!wantsStills) return;
    let url = "";
    const stop = pollSnapshots(
      [view],
      cameraMediaScheduler.nextSnapshotDelayMs(1800, 300),
      (_view, signal) => fetchCameraSnapshot(load, cameraFramePath(node, namespace, view, nodeUID), signal),
      (_view, still) => {
        if (url) URL.revokeObjectURL(url);
        url = still.url;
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

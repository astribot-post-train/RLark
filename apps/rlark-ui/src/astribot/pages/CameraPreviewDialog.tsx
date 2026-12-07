import { useEffect, useRef, useState } from "react";
import { Camera } from "lucide-react";
import { request } from "../../api";
import {
  cameraFramePath, camerasPath, cameraStreamPath, type CameraCell, type CameraFps, type CameraMediaClient, type CameraView,
} from "../lib/cameras";
import { cameraFrames, sameCameraFrame } from "../lib/cameraStream";
import { cameraDisplayLatency } from "../lib/cameraLatency";
import { cameraMediaScheduler, cameraWhepScheduler } from "../lib/cameraMediaScheduler";
import {
  cameraTransportPlan, phaseAfterWhepFailure, startScheduledStationWhepPreview, stationWhepEnabled, whepRetryBlocked,
  type WhepUiPhase,
} from "../lib/cameraWhep";
import { useCameraClock } from "../components/useCameraClock";
import "./CameraPreviewDialog.css";

// Open a single stream for the selected camera at the page's preview rate. A page with its own media client and no
// WHEP (the guest operator page) gets still frames only, and only of a camera that has sent one.
export function CameraPreviewDialog({ node, namespace, view, cell, zh, fps, onDismiss, allowWhep = true, mediaClient, nodeUID }: {
  node: string;
  namespace: string;
  view: CameraView;
  cell?: CameraCell;
  zh: boolean;
  fps: CameraFps;
  onDismiss: () => void;
  allowWhep?: boolean;
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
}) {
  const load = mediaClient?.request ?? request;
  const fetchable = cell?.present !== false && (!mediaClient || Boolean(cell?.frames));
  const dialog = useRef<HTMLDialogElement>(null);
  const [frame, setFrame] = useState<{ url: string; capturedAtMs?: number }>();
  const [actualFps, setActualFps] = useState<number | null>(null);
  const [latency, setLatency] = useState<ReturnType<typeof cameraDisplayLatency>>();
  const paint = useRef(0);
  const [liveGranted, setLiveGranted] = useState(false);
  const whepOn = allowWhep && stationWhepEnabled(node);
  const guestSnapshot = Boolean(mediaClient && !allowWhep);
  const previewIdentity = guestSnapshot ? [namespace, node, nodeUID].filter(Boolean).join(" · ") : node;
  const [whepGranted, setWhepGranted] = useState(false);
  const [whepPhase, setWhepPhase] = useState<WhepUiPhase>("off");
  const whepVideo = useRef<HTMLVideoElement>(null);
  const whepBlock = useRef<WhepUiPhase>("off");
  const whepQueued = whepOn && !whepGranted && whepPhase !== "mjpeg" && !whepRetryBlocked(whepPhase);
  const whepPlaying = whepGranted && whepPhase === "playing";
  const whepTransport = whepOn
    ? cameraTransportPlan({ whepEnabled: true, phase: whepQueued ? "rate-limited" : whepPhase, mjpegGranted: liveGranted })
    : undefined;
  const mjpegWanted = !guestSnapshot && (whepOn ? Boolean(whepTransport?.requestMjpeg) : true);
  const cameraClock = useCameraClock(node, namespace, fetchable && liveGranted && mjpegWanted, {
    requestJson: mediaClient?.requestJson,
    path: camerasPath(node, namespace, nodeUID),
    cacheKey: nodeUID ? `${namespace}/${node}/${nodeUID}` : undefined,
  });
  useEffect(() => {
    if (guestSnapshot || !fetchable) return;
    if (whepOn && !cameraTransportPlan({ whepEnabled: true, phase: whepPhase, mjpegGranted: false }).requestMjpeg) return;
    return cameraMediaScheduler.acquire(`dialog:${namespace}/${node}/${view}`, "dialog", setLiveGranted);
  }, [node, namespace, view, fetchable, whepOn, whepPhase, guestSnapshot]);
  const [reconnecting, setReconnecting] = useState(false);
  const [refusal, setRefusal] = useState("");
  const [foreground, setForeground] = useState(!document.hidden);
  useEffect(() => {
    if (!whepOn) return;
    const visibility = () => setForeground(!document.hidden);
    document.addEventListener("visibilitychange", visibility);
    return () => document.removeEventListener("visibilitychange", visibility);
  }, [whepOn]);
  const dismiss = useRef(onDismiss);
  dismiss.current = onDismiss;

  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (!element.open) element.showModal();
    const closed = () => dismiss.current();
    element.addEventListener("close", closed);
    // The element goes away with the component; closing it here would fire a close event during StrictMode's
    // effect replay and dismiss the dialog the replay just opened.
    return () => element.removeEventListener("close", closed);
  }, []);

  useEffect(() => {
    setFrame(undefined);
    setActualFps(null);
    setLatency(undefined);
    setReconnecting(false);
    if (!fetchable || guestSnapshot || !liveGranted || !mjpegWanted) return;
    let connection: AbortController | undefined;
    let retry = 0;
    let sample = 0;
    let url = "";
    let previousUrl = "";

    const connect = async () => {
      if (document.hidden || connection) return;
      const controller = new AbortController();
      connection = controller;
      let watchdog = 0;
      let lastFrame: Uint8Array | undefined;
      let distinct = 0;
      let measuredAt = 0;
      let reason = "";
      const resetWatchdog = () => {
        window.clearTimeout(watchdog);
        watchdog = window.setTimeout(() => controller.abort(), 8000);
      };
      resetWatchdog();
      try {
        sample = window.setInterval(() => {
          if (!measuredAt) return;
          const now = performance.now();
          setActualFps(distinct * 1000 / (now - measuredAt));
          setLatency((value) => value && now - value.displayAt < 2000 ? value : undefined);
          distinct = 0;
          measuredAt = now;
        }, 1000);
        for await (const { jpeg, capturedAtMs } of cameraFrames(cameraStreamPath(node, namespace, view, fps, nodeUID), controller.signal)) {
          if (connection !== controller || controller.signal.aborted) break;
          resetWatchdog();
          setReconnecting(false);
          if (sameCameraFrame(lastFrame, jpeg)) continue;
          lastFrame = jpeg;
          if (measuredAt) distinct++;
          else measuredAt = performance.now();
          if (previousUrl) URL.revokeObjectURL(previousUrl);
          previousUrl = url;
          url = URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" }));
          setFrame({ url, capturedAtMs });
        }
      } catch (error) {
        // A disconnected stream is retried below while the preview is visible.
        reason = (error as Error).message;
      } finally {
        window.clearTimeout(watchdog);
        controller.abort();
        if (connection === controller) {
          window.clearInterval(sample);
          connection = undefined;
          setActualFps(null);
          setLatency(undefined);
          setReconnecting(true);
          setRefusal(reason);
          if (!document.hidden) retry = window.setTimeout(() => void connect(), 1500);
        }
      }
    };

    const disconnect = () => {
      window.clearTimeout(retry);
      window.clearInterval(sample);
      window.cancelAnimationFrame(paint.current);
      const active = connection;
      connection = undefined;
      active?.abort();
    };
    const visibility = () => {
      if (document.hidden) {
        disconnect();
        setActualFps(null);
        setLatency(undefined);
      } else {
        void connect();
      }
    };
    document.addEventListener("visibilitychange", visibility);
    // Give the background stream time to close before opening the dialog stream.
    retry = window.setTimeout(() => void connect(), 100);
    return () => {
      document.removeEventListener("visibilitychange", visibility);
      disconnect();
      if (url) URL.revokeObjectURL(url);
      if (previousUrl) URL.revokeObjectURL(previousUrl);
    };
  }, [node, namespace, view, fetchable, guestSnapshot, fps, liveGranted, mjpegWanted, nodeUID]);

  useEffect(() => {
    whepBlock.current = "off";
  }, [node, namespace, view]);

  useEffect(() => {
    if (!whepOn || !foreground || cell?.present === false) return;
    return cameraWhepScheduler.acquire(`dialog:${namespace}/${node}/${view}`, "dialog", setWhepGranted);
  }, [whepOn, foreground, namespace, node, view, cell?.present]);

  useEffect(() => {
    if (!whepOn || !foreground || !whepGranted || cell?.present === false) return;
    if (whepRetryBlocked(whepBlock.current)) {
      setWhepPhase(whepBlock.current);
      return;
    }
    const video = whepVideo.current;
    if (!video) return;
    setWhepPhase("connecting");
    const preview = startScheduledStationWhepPreview({
      enabled: true,
      streamPath: cameraStreamPath(node, namespace, view, fps, nodeUID),
      namespace,
      origin: window.location.origin,
      request,
      video,
      onPlaying: () => setWhepPhase("playing"),
      onFailure: (failure) => {
        const phase = phaseAfterWhepFailure(failure);
        if (phase === "unauthorized") whepBlock.current = phase;
        setWhepPhase(phase);
      },
    });
    return () => {
      void preview.stop();
    };
  }, [whepOn, foreground, whepGranted, node, namespace, view, fps, cell?.present, nodeUID]);

  // Technical and 429 fallbacks use the still-frame endpoint, as does the guest's snapshot-only preview. 401/403
  // never reach it.
  useEffect(() => {
    if (!fetchable || (!guestSnapshot && (!whepOn || !whepTransport?.requestSnapshot))) return;
    let stopped = false;
    let timer = 0;
    let inFlight: AbortController | undefined;
    let url = "";
    const ask = async () => {
      if (inFlight || document.hidden) return;
      const controller = new AbortController();
      inFlight = controller;
      try {
        const response = await load(cameraFramePath(node, namespace, view, nodeUID), {
          signal: AbortSignal.any([controller.signal, AbortSignal.timeout(4000)]),
        });
        const blob = await response.blob();
        if (controller.signal.aborted) return;
        if (url) URL.revokeObjectURL(url);
        url = URL.createObjectURL(blob);
        setFrame({ url });
        setReconnecting(false);
      } catch {
        // Keep the last snapshot; do not open a WHEP offer from here.
      } finally {
        if (inFlight === controller) inFlight = undefined;
        if (!stopped && !document.hidden) timer = window.setTimeout(() => void ask(), cameraMediaScheduler.nextSnapshotDelayMs());
      }
    };
    timer = window.setTimeout(() => void ask(), cameraMediaScheduler.nextSnapshotDelayMs(1800, 300));
    return () => {
      stopped = true;
      inFlight?.abort();
      window.clearTimeout(timer);
      if (url) URL.revokeObjectURL(url);
    };
  }, [fetchable, guestSnapshot, whepOn, whepTransport?.requestSnapshot, node, namespace, view, nodeUID, load]);

  const measurePaint = (image: HTMLImageElement, shown: NonNullable<typeof frame>) => {
    window.cancelAnimationFrame(paint.current);
    paint.current = window.requestAnimationFrame(() => {
      if (document.hidden || !image.isConnected || image.currentSrc !== shown.url) return;
      setLatency(cameraDisplayLatency(shown.capturedAtMs, performance.now(), cameraClock.current));
    });
  };

  const title = `${cell?.name ?? view} · ${zh ? "相机" : "Camera"}`;
  return <dialog ref={dialog} className="station-camera-dialog" aria-labelledby="station-camera-dialog-title">
    <header className="station-camera-dialog-head">
      <div><span className="station-camera-dialog-eyebrow">{previewIdentity}</span><h3 id="station-camera-dialog-title">{title}</h3></div>
      <button type="button" className="secondary-button station-camera-dialog-close" onClick={() => dialog.current?.close()} aria-label={zh ? "关闭" : "Close"} autoFocus>×</button>
    </header>
    <div className="station-camera-dialog-frame">
      {whepOn && cell?.present !== false && <video ref={whepVideo} autoPlay playsInline muted hidden={!whepPlaying} style={whepPlaying ? { display: "block", width: "100%", height: "100%", objectFit: "contain" } : undefined} />}
      {whepPlaying ? null : whepPhase === "unauthorized" ? <div className="station-camera-dialog-blank"><span className="status status-stopped"><i />{zh ? "无权查看" : "Not authorized"}</span></div> : frame ? <img src={frame.url} alt={cell?.name ?? view} onLoad={(event) => measurePaint(event.currentTarget, frame)} /> : <div className="station-camera-dialog-blank"><Camera size={28} aria-hidden="true" /><span>{cell?.present === false ? (zh ? "这台机器人没有安装此相机" : "This camera is not fitted") : (zh ? "等待画面" : "Waiting for a frame")}</span></div>}
    </div>
    <footer className="station-camera-dialog-foot">
      {cell && cell.present !== false && <span className={`status status-${cell.tone}`}><i />{cell.badge}</span>}
      {cell?.present !== false && <small className="station-preview-actual-fps">{zh ? "实测" : "Measured"} {actualFps === null ? "—" : `${actualFps.toFixed(1)} FPS`}</small>}
      {cell?.present !== false && <small className="station-preview-latency" title={zh ? "从 ROS 采集时间戳到浏览器绘制机会的估算。± 为浏览器对时误差。" : "Estimate from ROS capture time to the browser paint opportunity. ± is the browser clock uncertainty."}>
        {zh ? "端到端延迟" : "End-to-end latency"} {latency ? `≈ ${Math.round(latency.elapsedMs)} ms (±${Math.ceil(latency.uncertaintyMs)} ms)` : "—"}
      </small>}
      {reconnecting && <small role="status">{zh ? "视频流中断，正在重连" : "Stream interrupted, reconnecting"}{refusal && ` · ${refusal}`}</small>}
      {cell?.note && <small>{cell.note}</small>}
      {cell?.advice && <small>{cell.advice}</small>}
    </footer>
    <div className="station-toast-host" aria-live="polite" />
  </dialog>;
}

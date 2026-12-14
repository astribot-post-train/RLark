import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { Camera } from "lucide-react";
import { request } from "../../api";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import { useCameraClock } from "../components/useCameraClock";
import { useStationWhep } from "../components/useStationWhep";
import {
  cameraFramePath,
  camerasPath,
  cameraStreamPath,
  formatCameraMilliseconds,
  readCameraAge,
  type CameraCell,
  type CameraFps,
  type CameraMediaClient,
  type CameraView,
} from "../lib/cameras";
import { cameraTransportPlan, stationWhepEnabled, whepRetryBlocked } from "../lib/cameraWhep";
import { cameraFrames, sameCameraFrame } from "../lib/cameraStream";

// A robot's cameras as the tile's media surface: the main view streams at the page's preview rate, and the strip
// of smaller views refreshes a still frame every five seconds. A frame click enlarges that camera and never
// expands the card. The card stops its stream while it is off screen, the tab is hidden, the robot is offline or
// the detail/zoom dialog is open, which then owns the only stream.
type Snapshot = { url: string; age?: number; fetchMs: number; receivedAt: number };
// Each camera's last picture ("<namespace>/<node>/<view>"), kept through what starts a preview anew (scrolled away and
// back, a live slot given or taken, the robot's cameras restarting): a tile shows it until the next one comes.
const lastShots = new Map<string, Snapshot>();
// The newest streamed frame: its capture time, the camera's reported age and the time the response arrived.
type LiveFrame = { capturedAtMs?: number; ageSeconds?: number; fetchMs?: number; receivedAt: number };

export function CameraWall({ cells, node, namespace, zh, online, expanded = false, fps, measuredFps, onZoom, overlayTop, liveEnabled = true, monitor = false, placeholder, versions = {},
  allowWhep = true, mediaClient, nodeUID, mediaActive = true }: {
  cells: CameraCell[];
  // Each camera's version (firmware or USB device release), on its own line under its frame age and fetch time.
  versions?: Partial<Record<CameraView, string>>;
  node: string;
  namespace: string;
  zh: boolean;
  online: boolean;
  expanded?: boolean;
  liveEnabled?: boolean;
  monitor?: boolean;
  // What stands in the picture's place while there is none to show: why.
  placeholder?: string;
  fps: CameraFps;
  measuredFps: RefObject<HTMLSpanElement | null>;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
  overlayTop?: (metrics: RefObject<HTMLSpanElement | null>, version?: string) => ReactNode;
  allowWhep?: boolean;
  // Another page's way to fetch frames (the guest operator page); nodeUID pins those requests to the listed node.
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
  // False keeps the tile from fetching any picture.
  mediaActive?: boolean;
}) {
  const load = mediaClient?.request ?? request;
  const wall = useRef<HTMLDivElement>(null);
  const bigImage = useRef<HTMLImageElement>(null);
  const metrics = useRef<HTMLSpanElement>(null);
  const live = useRef<LiveFrame | undefined>(undefined);
  const [visible, setVisible] = useState(false);
  const [hasLiveFrame, setHasLiveFrame] = useState(false);
  const shotKey = (view: CameraView) => `${namespace}/${node}/${view}`;
  const [frames, setFrames] = useState<Partial<Record<CameraView, Snapshot>>>(() => Object.fromEntries(
    cells.flatMap((cell) => { const shot = lastShots.get(shotKey(cell.view)); return shot ? [[cell.view, shot]] : []; })));
  const keepShot = (view: CameraView, shot: Snapshot) => {
    const previous = lastShots.get(shotKey(view));
    lastShots.set(shotKey(view), shot);
    setFrames((current) => ({ ...current, [view]: shot }));
    if (previous) window.setTimeout(() => URL.revokeObjectURL(previous.url), 1000);
  };
  const [big, ...small] = cells;
  // Only a camera that has sent a frame can be streamed; the detail and zoom dialogs take over the picture.
  const streamView = big?.frames && big.present !== false ? big.view : undefined;
  const [foreground, setForeground] = useState(!document.hidden);
  const [liveGranted, setLiveGranted] = useState(false);
  const whepOn = allowWhep && stationWhepEnabled(node);
  const whepVideo = useRef<HTMLVideoElement>(null);
  const leaseID = `${monitor ? "wall" : "card"}:${namespace}/${node}`;
  const previewActive = visible && foreground && !expanded && online;
  const wantsLive = mediaActive && previewActive && liveEnabled && streamView !== undefined;
  const { granted: whepGranted, phase: whepPhase } = useStationWhep(whepVideo, {
    leaseID,
    priority: "card",
    node,
    namespace,
    view: streamView,
    fps,
    nodeUID,
    enabled: whepOn && wantsLive,
  });
  // JPEG/MJPEG stays as it is when the flag is off. With WHEP on, MJPEG starts
  // only after a technical failure and only when this scheduler grants a slot.
  const whepQueued = whepOn && previewActive && streamView !== undefined && !whepGranted
    && whepPhase !== "mjpeg" && !whepRetryBlocked(whepPhase);
  const whepPlaying = whepGranted && whepPhase === "playing";
  const whepTransport = whepOn
    ? cameraTransportPlan({ whepEnabled: true, phase: whepQueued ? "rate-limited" : whepPhase, mjpegGranted: liveGranted })
    : undefined;
  const mjpegWanted = whepOn ? Boolean(wantsLive && whepTransport?.requestMjpeg) : wantsLive;
  const streaming = mjpegWanted && liveGranted;
  const cameraClock = useCameraClock(node, namespace, mediaActive && streaming, {
    requestJson: mediaClient?.requestJson,
    path: camerasPath(node, namespace, nodeUID),
    cacheKey: nodeUID ? `${namespace}/${node}/${nodeUID}` : undefined,
  });
  const stripKey = !mediaActive || monitor ? "" : small.filter((cell) => cell.frames).map((cell) => cell.view).join(",");
  const snapshotMain = !mediaActive ? undefined
    : whepOn ? (whepTransport?.requestSnapshot ? streamView : undefined) : (!streaming && streamView);
  const snapshotKey = [snapshotMain, stripKey].filter(Boolean).join(",");

  useEffect(() => {
    const visibility = () => setForeground(!document.hidden);
    document.addEventListener("visibilitychange", visibility);
    return () => document.removeEventListener("visibilitychange", visibility);
  }, []);

  useEffect(() => {
    if (!wantsLive) return;
    if (whepOn && !cameraTransportPlan({ whepEnabled: true, phase: whepPhase, mjpegGranted: false }).requestMjpeg) return;
    const release = cameraMediaScheduler.acquire(leaseID, "card", setLiveGranted);
    return release;
  }, [leaseID, wantsLive, whepOn, whepPhase]);

  const pin = () => {
    for (const activeID of cameraMediaScheduler.getStats().activeIds) {
      if (activeID !== leaseID && activeID.startsWith("card:")) cameraMediaScheduler.promote(activeID, "card");
    }
    cameraMediaScheduler.promote(leaseID, "pinned");
  };

  useEffect(() => {
    const element = wall.current;
    if (!element) return;
    if (typeof IntersectionObserver === "undefined") {
      setVisible(true);
      return;
    }
    const observer = new IntersectionObserver((entries) => setVisible(entries.some((entry) => entry.isIntersecting)), { rootMargin: "0px" });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  // The strip stays a slow still preview: one frame per view every five seconds, paused while the tab is hidden
  // and torn down (timers, in-flight requests, object URLs) when the card stops.
  useEffect(() => {
    if (!previewActive || !snapshotKey) return;
    const snapshotViews = snapshotKey.split(",") as CameraView[];
    let inFlight: AbortController | undefined;
    let timer = 0;
    let stopped = false;
    const schedule = () => {
      timer = window.setTimeout(() => void ask(), cameraMediaScheduler.nextSnapshotDelayMs());
    };
    const ask = async () => {
      if (inFlight || document.hidden) return;
      const batch = new AbortController();
      inFlight = batch;
      try {
        for (const view of snapshotViews) {
          if (batch.signal.aborted || document.hidden) return;
          const started = performance.now();
          try {
            const signal = AbortSignal.any([batch.signal, AbortSignal.timeout(4000)]);
            const response = await load(cameraFramePath(node, namespace, view, nodeUID), { signal });
            const blob = await response.blob();
            if (batch.signal.aborted) return;
            const receivedAt = performance.now();
            keepShot(view, {
              url: URL.createObjectURL(blob),
              age: readCameraAge(response.headers.get("X-Age-Seconds")),
              fetchMs: receivedAt - started,
              receivedAt,
            });
          } catch {
            // Keep the last picture until the next successful fetch.
          }
        }
      } finally {
        inFlight = undefined;
        if (!stopped && !document.hidden) schedule();
      }
    };
    // The first one at once where there is no picture yet; the jitter keeps a wall of cards from asking together.
    timer = window.setTimeout(() => void ask(), Math.random() * (snapshotViews.every((view) => lastShots.has(shotKey(view))) ? 1500 : 300));
    return () => {
      stopped = true;
      inFlight?.abort();
      window.clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [previewActive, node, namespace, snapshotKey, nodeUID, load]);

  // The main camera streams at the card's rate. Frames are painted straight onto the <img> and the frame-age /
  // fetch-time / measured-rate lines straight onto their DOM nodes, throttled by requestAnimationFrame for the
  // first two and by the one-second tick for the rate, so a 30 FPS preview never re-renders React. Changing the
  // rate aborts the old stream before opening the new one, so there is never more than one subscription; hiding
  // the tab closes it and coming back reopens exactly one.
  useEffect(() => {
    const paint = () => {
      const target = metrics.current;
      if (!target) return;
      const shot = live.current;
      if (!shot) { target.textContent = ""; return; }
      const at = performance.now();
      const age = shot.ageSeconds !== undefined
        ? shot.ageSeconds * 1000
        : shot.capturedAtMs !== undefined && cameraClock.current
          ? Math.max(0, at + cameraClock.current.offsetMs - shot.capturedAtMs)
          : undefined;
      // A frame kept for more than ten seconds is stale even if the service reported a smaller age for it.
      const stale = at - shot.receivedAt >= 10000 || (age !== undefined && age >= 5000);
      target.textContent = [
        big ? `${big.name} · ${zh ? "帧龄" : "Frame age"} ${formatCameraMilliseconds(age)}` : "",
        `${zh ? "取图" : "Fetch"} ${formatCameraMilliseconds(shot.fetchMs)}`,
        stale && (zh ? "画面已过期" : "Stale frame"),
      ].filter(Boolean).join(" · ");
    };
    // The measured rate counts distinct JPEGs over about one second, so it follows what the browser really
    // painted rather than the requested rate. While there is nothing to measure the label says what the picture is.
    let distinct = 0;
    let measuredAt = 0;
    let refusal = "";
    const showMeasuredFps = (rate: number | null) => {
      if (!measuredFps.current) return;
      measuredFps.current.textContent = rate === null ? (zh ? "抽帧" : "Snapshots") : `${zh ? "实测" : "Measured"} ${rate.toFixed(1)} FPS`;
      measuredFps.current.title = rate === null && refusal
        ? (zh ? `实时流没有开起来：${refusal}；先显示抽帧，会自动重试` : `The live stream did not start: ${refusal}; a snapshot stands in and it retries by itself`)
        : rate === null ? (zh ? "实时流还没有画面（正在连接，或被 Gateway 的路数上限、网络挡住），先显示抽帧，会自动重试" : "The live stream has no picture yet (connecting, or refused by the Gateway's stream limit or the network); a snapshot stands in and it retries by itself")
        : (zh ? "约一秒内浏览器收到的不同画面" : "Different frames the browser received in about a second");
    };
    const resetRate = () => {
      distinct = 0;
      measuredAt = 0;
      showMeasuredFps(null);
    };
    const clear = () => {
      live.current = undefined;
      resetRate();
      if (metrics.current) metrics.current.textContent = "";
    };
    setHasLiveFrame(false);
    if (!streaming || !streamView) {
      clear();
      return;
    }
    // The <img> is stable for the life of this effect; capture it so cleanup does not read a changed ref.
    const image = bigImage.current;
    let connection: AbortController | undefined;
    let still: AbortController | undefined;
    let retry = 0;
    let url = "";
    let previousUrl = "";
    let hasFrame = false;
    let painting = 0;
    // Keep the last URL alive while the browser decodes the replacement.
    const showImage = (next: string) => {
      if (image) image.src = next;
      if (previousUrl) URL.revokeObjectURL(previousUrl);
      previousUrl = url;
      url = next;
    };
    const schedulePaint = () => {
      if (painting) return;
      painting = window.requestAnimationFrame(() => { painting = 0; paint(); });
    };

    const connect = async () => {
      if (document.hidden || connection) return;
      const controller = new AbortController();
      connection = controller;
      let watchdog = 0;
      let lastFrame: Uint8Array | undefined;
      let firstFrameFetch: number | undefined;
      const started = performance.now();
      refusal = "";
      const resetWatchdog = () => {
        window.clearTimeout(watchdog);
        watchdog = window.setTimeout(() => controller.abort(), 8000);
      };
      resetWatchdog();
      try {
        for await (const { jpeg, capturedAtMs, ageSeconds } of cameraFrames(cameraStreamPath(node, namespace, streamView, fps, nodeUID), controller.signal)) {
          if (connection !== controller || controller.signal.aborted) break;
          resetWatchdog();
          if (sameCameraFrame(lastFrame, jpeg)) continue;
          lastFrame = jpeg;
          const receivedAt = performance.now();
          // The measuring window opens at the first frame, so connecting does not read as a low rate.
          if (measuredAt) distinct++;
          else measuredAt = receivedAt;
          showImage(URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" })));
          // Fetch time runs from opening the stream to the first complete JPEG.
          firstFrameFetch ??= receivedAt - started;
          live.current = { capturedAtMs, ageSeconds, fetchMs: firstFrameFetch, receivedAt };
          if (!hasFrame) { hasFrame = true; setHasLiveFrame(true); }
          schedulePaint();
        }
      } catch (error) {
        // A disconnected stream is retried below while the card is on screen.
        refusal = (error as Error).message;
      } finally {
        window.clearTimeout(watchdog);
        controller.abort();
        if (connection === controller) {
          connection = undefined;
          resetRate();
          // Keep the last frame's record so the metrics line can turn stale if the picture stays for ten seconds.
          schedulePaint();
          // A gateway that cannot stream still has its still-frame endpoint: show one instead of a blank card,
          // and retry the stream less often while the still is what the card shows.
          if (!document.hidden) {
            if (!hasFrame) void fetchStill();
            retry = window.setTimeout(() => void connect(), hasFrame ? 1500 : 5000);
          }
        }
      }
    };
    const fetchStill = async () => {
      if (document.hidden || still || connection) return;
      const controller = new AbortController();
      still = controller;
      const started = performance.now();
      try {
        const response = await load(cameraFramePath(node, namespace, streamView, nodeUID), { signal: AbortSignal.any([controller.signal, AbortSignal.timeout(4000)]) });
        const blob = await response.blob();
        if (controller.signal.aborted) return;
        const receivedAt = performance.now();
        showImage(URL.createObjectURL(blob));
        live.current = { ageSeconds: readCameraAge(response.headers.get("X-Age-Seconds")), fetchMs: receivedAt - started, receivedAt };
        setHasLiveFrame(true);
        paint();
      } catch {
        // The stream keeps retrying; a still frame is only the fallback when it cannot.
      } finally {
        if (still === controller) still = undefined;
      }
    };
    const disconnect = () => {
      window.clearTimeout(retry);
      const active = connection;
      connection = undefined;
      active?.abort();
      const pendingStill = still;
      still = undefined;
      pendingStill?.abort();
      resetRate();
    };
    const visibility = () => {
      if (document.hidden) {
        disconnect();
        live.current = undefined;
        paint();
      } else {
        void connect();
      }
    };
    document.addEventListener("visibilitychange", visibility);
    // One timer paints the frame-age line and closes the measured-rate window, so the rate is at most one
    // DOM write per second and never one per frame.
    const tick = window.setInterval(() => {
      if (document.hidden) return;
      paint();
      if (!measuredAt) return;
      const now = performance.now();
      showMeasuredFps(distinct * 1000 / (now - measuredAt));
      distinct = 0;
      measuredAt = now;
    }, 1000);
    showMeasuredFps(null);
    // Give the revoked stream's abort time to reach the HTTP peer before handoff.
    retry = window.setTimeout(() => void connect(), 100);
    return () => {
      document.removeEventListener("visibilitychange", visibility);
      disconnect();
      window.clearInterval(tick);
      window.cancelAnimationFrame(painting);
      // The stream's last picture stays until a still or the next stream replaces it.
      if (url) keepShot(streamView, { url, age: live.current?.ageSeconds, fetchMs: live.current?.fetchMs ?? 0, receivedAt: live.current?.receivedAt ?? performance.now() });
      if (previousUrl) URL.revokeObjectURL(previousUrl);
      if (image) image.removeAttribute("src");
      clear();
    };
    // The stream follows the card, the machine and the page's rate; changing any of them aborts the old stream.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [streaming, node, namespace, streamView, fps, zh, nodeUID, load]);

  // A card that does not stream says so, and why, where a streaming one shows its rate.
  useEffect(() => {
    const label = measuredFps.current;
    if (streaming || !label) return;
    const snapshots = mediaActive && online && streamView && !whepPlaying;
    label.textContent = snapshots ? (zh ? "抽帧" : "Snapshots") : "";
    label.title = !snapshots ? ""
      : !liveEnabled ? (zh ? "页面选了省流抽帧，每几秒一帧" : "The page is set to snapshots: a frame every few seconds")
        : (zh ? "实时流已到页面设置的最大路数，每几秒一帧；点画面右下角可让它开流" : "The page's live-stream maximum is in use: a frame every few seconds; click the picture's lower right corner to stream it");
  }, [streaming, node, namespace, online, streamView, whepPlaying, liveEnabled, mediaActive, fps, zh, measuredFps]);

  const bigTitle = big ? [big.badge, big.note, big.advice].filter(Boolean).join(" · ") : undefined;
  const metricsFor = (cell: CameraCell) => {
    if (cell.present === false) return "";
    const shot = frames[cell.view];
    const at = performance.now();
    const stale = shot && ((shot.age ?? 0) >= 5 || at - shot.receivedAt >= 10000);
    const age = formatCameraMilliseconds(shot?.age === undefined ? undefined : shot.age * 1000);
    return [
      `${zh ? "帧龄" : "Frame age"} ${age}`,
      `${zh ? "取图" : "Fetch"} ${formatCameraMilliseconds(shot?.fetchMs)}`,
      stale && (zh ? "画面已过期" : "Stale frame"),
    ].filter(Boolean).join(" · ");
  };
  return <div ref={wall} className="station-tile-media" role="group" aria-label={zh ? "相机" : "Cameras"}>
    <div className="station-tile-main">
      {big ? <button type="button" className={`station-camera is-big${big.present === false ? " is-missing" : ""}`}
        onClick={(event) => onZoom(big.view, event.currentTarget)} aria-haspopup="dialog"
        aria-label={`${big.name} · ${big.badge}`} title={bigTitle}>
        <span className={`station-camera-frame is-${big.tone}`}>
          {big.present === false
            ? <span aria-hidden="true">—</span>
            : <>
              {whepOn && <video ref={whepVideo} autoPlay playsInline muted hidden={!whepPlaying} style={whepPlaying ? { display: "block", width: "100%", height: "100%", objectFit: "contain" } : undefined} />}
              {whepPhase === "unauthorized"
                ? <span className="status status-stopped"><i />{zh ? "无权查看" : "Not authorized"}</span>
                : whepPlaying || (streaming && hasLiveFrame) ? null : !placeholder && frames[big.view] ? <img src={frames[big.view]?.url} alt="" /> : placeholder ? <span className="station-tile-placeholder">{placeholder}</span> : big.tone === "failed" ? <span className="station-tile-placeholder">{big.name} · {big.badge}</span> : <Camera size={22} aria-hidden="true" />}
              <img ref={bigImage} alt="" hidden={!streaming || !hasLiveFrame} />
            </>}
        </span>
      </button> : <div className="station-camera is-big is-empty" aria-hidden="true">
        <span className="station-camera-frame"><Camera size={22} aria-hidden="true" /></span>
      </div>}
      {overlayTop?.(metrics, big && versions[big.view])}
      {(!whepOn || whepPhase === "mjpeg") && wantsLive && !liveGranted && <button type="button" className="station-camera-pin" onClick={pin}>
        {zh ? "抽帧预览 · 点击开流" : "Snapshots · Click for live"}
      </button>}
      {whepOn && (whepQueued || whepPhase === "rate-limited") && previewActive && liveEnabled && <span className="station-camera-pin">{zh ? "抽帧预览" : "Snapshots"}</span>}
      {!liveEnabled && mediaActive && previewActive && <span className="station-camera-pin">{zh ? "抽帧预览" : "Snapshots"}</span>}
    </div>
    {!monitor && small.length > 0 && <div className="station-tile-strip" role="group" aria-label={zh ? "其余相机" : "Other cameras"}>
      {small.map((cell) => <button key={cell.view} type="button" className={`station-camera${cell.present === false ? " is-missing" : ""}`}
        onClick={(event) => onZoom(cell.view, event.currentTarget)} aria-haspopup="dialog"
        aria-label={`${cell.name} · ${cell.badge}`} title={[cell.badge, metricsFor(cell), versions[cell.view], cell.note, cell.advice].filter(Boolean).join(" · ")}>
        <span className={`station-camera-frame is-${cell.tone}`}>{!placeholder && frames[cell.view] ? <img src={frames[cell.view]?.url} alt="" /> : cell.present === false ? <span aria-hidden="true">—</span> : <Camera size={16} aria-hidden="true" />}</span>
        {cell.present !== false && !placeholder && <small className="station-camera-metrics">
          <span>{metricsFor(cell)}</span>
          {versions[cell.view] && <span>{versions[cell.view]}</span>}
        </small>}
        <span className="station-camera-caption"><strong>{cell.name}</strong><span className={`station-camera-state is-${cell.tone}`}><i />{cell.badge}</span></span>
      </button>)}
    </div>}
  </div>;
}

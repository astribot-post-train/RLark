import { memo, useCallback, useEffect, useRef, useState, useSyncExternalStore, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { Camera, ChevronDown, ExternalLink } from "lucide-react";
import { request } from "../../api";
import { stationsApi, type StationItem } from "../api";
import type { ClusterSummary, CRDNode } from "../../types";
import { NodeName, type NodeRef } from "../components/NodeName";
import { RobotPoseButton, RobotPoseStatus, RobotStopButton } from "../components/RobotControls";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { RobotRollCall } from "../components/RobotRollCall";
import type { Machine } from "../lib/siteNodeDisplay";
import type { RobotPowerRequest } from "../components/useRobotPower";
import { cameraMediaScheduler, cameraWhepScheduler } from "../lib/cameraMediaScheduler";
import { useCameraClock } from "../components/useCameraClock";
import {
  cameraCells,
  cameraFramePath,
  camerasPath,
  cameraStreamPath,
  formatCameraMilliseconds,
  guestSnapshotCells,
  publishedCameras,
  readCameraAge,
  type CameraCell,
  type CameraFps,
  type CameraMediaClient,
  type CameraView,
} from "../lib/cameras";
import { robotVersions } from "../lib/robotVersions";
import {
  cameraTransportPlan, phaseAfterWhepFailure, startScheduledStationWhepPreview, stationWhepEnabled, whepRetryBlocked,
  type WhepUiPhase,
} from "../lib/cameraWhep";
import { cameraFrames, sameCameraFrame } from "../lib/cameraStream";
import { readRejoinObservation, subscribeRejoinObservation } from "../lib/robotRejoinTask";
import { stationFacts } from "../lib/stationDrawer";
import { shortUID, stationNetworkState, stationPhase, stationPhaseLabel, stationRecoveryHint, stationStatusClass } from "../lib/stationDisplay";
import {
  outstandingRestartText, restartProgressText,
  type NodeRestartObservation, type NodeRestartOutstanding, type NodeRestartProgress,
} from "../lib/nodeRestart";
import {
  admissionStateClass, admissionStateLabel, machineModel, robotMaintenanceLabel, robotMaintenanceState,
  robotPowerActionBlocked, robotPowerActionTiming, robotPowerActionWait, robotPowerDesired, robotPowerState,
  robotPowerCodes, robotPowerStateNote, robotRepair, robotRepairTag, robotSelfCheckFailures, robotSelfCheckLabel,
  robotSelfCheckState, type NodeAdmission, type RobotPowerAction, type SiteNode,
} from "../lib/siteNodeDisplay";
import { desiredPoseView, robotPoseDesired } from "../lib/robotPose";
import { vendorPageURL } from "../lib/nodeNetwork";
import { vendorCodesLabel } from "../lib/vendorCodes";
import { headsetState, parseRobotVR } from "../lib/robotVR";
import { NetworkBadge } from "./StationFields";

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
  const [whepGranted, setWhepGranted] = useState(false);
  const [whepPhase, setWhepPhase] = useState<WhepUiPhase>("off");
  const whepVideo = useRef<HTMLVideoElement>(null);
  const whepBlock = useRef<WhepUiPhase>("off");
  const leaseID = `${monitor ? "wall" : "card"}:${namespace}/${node}`;
  const previewActive = visible && foreground && !expanded && online;
  const wantsLive = mediaActive && previewActive && liveEnabled && streamView !== undefined;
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

  useEffect(() => {
    whepBlock.current = "off";
  }, [node, namespace, streamView]);

  useEffect(() => {
    if (!whepOn || !wantsLive) return;
    return cameraWhepScheduler.acquire(leaseID, "card", setWhepGranted);
  }, [leaseID, whepOn, wantsLive]);

  // One peer connection for this preview. The flag gates the POST; cleanup
  // DELETEs the same-origin session and closes the peer on every exit.
  useEffect(() => {
    if (!whepOn || !wantsLive || !whepGranted || !streamView) return;
    if (whepRetryBlocked(whepBlock.current)) {
      setWhepPhase(whepBlock.current);
      return;
    }
    const video = whepVideo.current;
    if (!video) return;
    setWhepPhase("connecting");
    const preview = startScheduledStationWhepPreview({
      enabled: true,
      streamPath: cameraStreamPath(node, namespace, streamView, fps, nodeUID),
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
  }, [whepOn, wantsLive, whepGranted, node, namespace, streamView, fps, nodeUID]);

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
    const clear = () => {
      live.current = undefined;
      distinct = 0;
      measuredAt = 0;
      showMeasuredFps(null);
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
          const next = URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" }));
          if (image) image.src = next;
          if (previousUrl) URL.revokeObjectURL(previousUrl);
          previousUrl = url;
          url = next;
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
          distinct = 0;
          measuredAt = 0;
          showMeasuredFps(null);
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
        const next = URL.createObjectURL(blob);
        if (image) image.src = next;
        if (previousUrl) URL.revokeObjectURL(previousUrl);
        previousUrl = url;
        url = next;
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
      distinct = 0;
      measuredAt = 0;
      showMeasuredFps(null);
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

// The card says a robot's state in two or three words; the open detail has the full wording.
const cardPowerDesired = (state: string, zh: boolean) =>
  state === "ready" ? (zh ? "运行" : "Run")
    : state === "powered" ? (zh ? "已上电" : "Powered")
      : state === "off" ? (zh ? "下电" : "Off")
        : state;
const cardPowerActual = (state: string | null, zh: boolean) =>
  state === "ready" ? (zh ? "运行中" : "Running")
    : state === "powered" ? (zh ? "已上电" : "Powered")
      : state === "off" ? (zh ? "未上电" : "Off")
        : state === "estop" ? (zh ? "急停" : "E-stop")
          : state === "fault" ? (zh ? "硬件报错" : "Hardware error")
            : state === "unknown" ? (zh ? "读不到" : "Unreadable")
              : "";

// What a just-sent power request reads on its card: the command on its way, then the Gateway's acceptance, then
// what the robot itself reports within the action's bounded window.
const powerRequestText = (request: RobotPowerRequest, zh: boolean): { text: string; title: string } => {
  const timing = request.action ? robotPowerActionTiming(request.action, zh) : "";
  const wait = request.action ? robotPowerActionWait(request.action, zh) : "";
  if (request.phase === "sending") {
    return { text: zh ? "请求中…" : "Sending…", title: zh ? "命令正在发送" : "The command is on its way" };
  }
  if (request.phase === "accepted") {
    return {
      text: [zh ? "已受理" : "Accepted", request.waiting || timing].filter(Boolean).join(" · "),
      title: [zh ? "Gateway 已受理，机器人还没上报到目标状态" : "Accepted by the Gateway; the robot has not reported the target state yet", wait, request.waiting && `${zh ? "电源服务" : "Power service"}: ${request.waiting}`].filter(Boolean).join(" · "),
    };
  }
  if (request.phase === "observed") {
    return { text: zh ? "已生效" : "Applied", title: zh ? "机器人已上报目标状态" : "The robot reports the target state" };
  }
  if (request.phase === "unconfirmed") {
    return {
      text: zh ? "已受理，未观测到" : "Accepted, not observed",
      title: [zh ? "限时内没有观测到目标状态" : "The target state was not observed in time", request.waiting ? `${zh ? "电源服务" : "Power service"}: ${request.waiting}` : (zh ? "原因见节点注解 rlark.io/power 的 waiting" : "See the Node annotation rlark.io/power (waiting)")].join(" · "),
    };
  }
  return { text: zh ? "失败" : "Failed", title: request.error || (zh ? "命令失败" : "The command failed") };
};

export type StationCardVariant = "robot" | "control";

// The recovery entry of a station the plane does not see as Bound: the page's normal load re-reads the node and the
// site network, and says where a browser-side check stops.
export interface StationRecheck {
  pending: boolean;
  run: () => void;
}

// The recovery line's Rejoin for a robot. A joined robot submits the station rejoin API; every other case only
// explains why it will not, and then offers the manual entry. The primary button never navigates.
export interface StationRejoinTask {
  phase: string;
  text: string;
  title: string;
  alert: boolean;
}

export interface StationRejoinControl {
  // Station key. Stage text for this key is subscribed here, so a poll does not re-render the page.
  liveKey: string;
  // The assessment shown when this robot must not be submitted automatically.
  notice?: string;
  // The button's tooltip.
  reason: string;
  // True while the submit is in flight or the NodeOperation is not terminal.
  pending: boolean;
  // The real task phase, when one is known for this cluster, node and operation.
  task?: StationRejoinTask;
  press: () => void;
  manual: () => void;
}

function readEmptyRejoin(): StationRejoinTask | undefined {
  return undefined;
}

// The administrator's whole-machine restart: a one-shot Node label the robot's tuner acts on once. The card shows the
// records it read from the Node and the progress the page is following, and leaves the tuner's own guards in charge.
export interface StationRestart {
  available: boolean;
  pending: boolean;
  blocked?: string;
  request?: NodeRestartProgress;
  outstanding?: NodeRestartOutstanding;
  observation?: NodeRestartObservation;
  start: () => void;
}

interface StationCardProps {
  station: StationItem;
  cluster?: ClusterSummary;
  node: NodeRef;
  siteNode?: SiteNode;
  cameraReport?: string;
  admission?: NodeAdmission;
  labels?: Record<string, string>;
  // The Node's annotation rlark.io/power.
  powerNote?: string;
  siteDataState: "loading" | "ready" | "unavailable";
  now: number;
  zh: boolean;
  expanded: boolean;
  chosen: boolean;
  power: { pending: boolean; press: (action: RobotPowerAction, label: string) => void; request?: RobotPowerRequest };
  restart?: StationRestart;
  recheck: StationRecheck;
  rejoin: StationRejoinControl;
  variant: StationCardVariant;
  liveEnabled: boolean;
  fps: CameraFps;
  onToggle: () => void;
  onChoose: (checked: boolean) => void;
  // The Machine of a robot that passes between its vendor and RLark.
  holderMachine?: Machine;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
  // "guest" is the robot operator's page: power, driver, hold-to-home and restart, plus JPEG snapshots of a
  // bound robot. None of the administrator's other controls (holder, vendor page, call, desired pose, rejoin).
  surface?: "admin" | "guest";
  guestActions?: ReactNode;
  chooseDisabled?: boolean;
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
  // The guest page sets this when it may ask for pictures. The administrator's card always may.
  mediaActive?: boolean;
}

export const StationCard = memo(function StationCard({
  station, cluster, node, siteNode, admission, labels, powerNote, siteDataState, now, zh, expanded, chosen, power, restart, recheck, rejoin, variant, liveEnabled, fps,
  onToggle, onChoose, holderMachine, onZoom, cameraReport, surface = "admin", guestActions, chooseDisabled = false, mediaClient, nodeUID,
  mediaActive: guestMediaActive,
}: StationCardProps) {
  const admin = surface === "admin";
  const subscribeRejoin = useCallback((listener: () => void) => subscribeRejoinObservation(rejoin.liveKey, listener), [rejoin.liveKey]);
  const readRejoin = useCallback(() => readRejoinObservation(rejoin.liveKey), [rejoin.liveKey]);
  const observedRejoin = useSyncExternalStore(subscribeRejoin, readRejoin, readEmptyRejoin);
  const rejoinView = observedRejoin ?? rejoin.task;
  const phase = stationPhase(station);
  const retired = phase === "Retired";
  const robot = variant === "robot";
  const control = variant === "control";
  const facts = stationFacts(station, cluster, now, zh);
  const powerNow = robotPowerState(labels);
  const powerDesired = robotPowerDesired(labels);
  const selfCheck = robotSelfCheckState(labels);
  const maintenance = robotMaintenanceState(labels);
  const nodeAnnotations = (node?.metadata as { annotations?: Record<string, string> } | undefined)?.annotations;
  const repair = robotRepair(nodeAnnotations?.["rlark.io/repair"]);
  const selfCheckFailures = selfCheck === "failed" ? robotSelfCheckFailures(nodeAnnotations?.["rlark.io/self-check"]).join("、") : "";
  const repairTag = robotRepairTag(repair, zh);
  // The VR headset on the robot's Orin, if one is plugged in: a state to show, nothing waits on it.
  const headset = parseRobotVR(nodeAnnotations?.["rlark.io/vr"])?.headsets[0];
  const headsetView = headset && headsetState(headset, zh);
  const vendorPage = vendorPageURL({ ...node, metadata: { ...node.metadata, labels } } as CRDNode);
  // The tile always carries both power actions, both driver actions, home and its stop, grouped by function. What the
  // current state cannot act on stays visible but disabled, with the reason in its tooltip and on the note line; the
  // robot's power service still has the final say over any command that is sent.
  const actionGroups: { key: "power" | "driver"; label: string; actions: { action: RobotPowerAction; label: string }[] }[] = [
    { key: "power", label: zh ? "电源" : "Power", actions: [
      { action: "power_on", label: zh ? "上电" : "Power on" },
      { action: "power_off", label: zh ? "下电" : "Power off" },
    ] },
    { key: "driver", label: zh ? "驱动" : "Driver", actions: [
      { action: "driver_on", label: zh ? "启动驱动" : "Start driver" },
      { action: "driver_off", label: zh ? "关闭驱动" : "Stop driver" },
    ] },
  ];
  const held = labels?.["rlark.io/robot-holder"] === "vendor";
  // A robot RLark holds but the plane does not see: the power and camera states on its Node are its last report, so
  // the card says offline instead of repeating them as if they were live.
  const offline = !held && phase !== "Bound";
  // Why the robot is not what is wanted, by the vendor's codes: a fault's, or those a driver that falls at once fell on.
  const powerCodes = held ? "" : robotPowerCodes(nodeAnnotations?.["rlark.io/power"]);
  const codesNote = powerCodes && (powerNow === "fault" || (powerNow === "powered" && powerDesired === "ready"))
    ? `${powerNow === "fault" ? "" : zh ? "驱动起不来，" : "The driver does not stay up, "}${zh ? "厂商码" : "vendor codes"} ${vendorCodesLabel(powerCodes, zh)}` : "";
  // RLark is bound by no Run (user 12-08): its controls stay usable and interrupt the Run that holds the robot.
  const runNote = !held && labels?.["rlark.io/robot-claim"] ? (zh ? "Run 占用中，RLark 的上下电、驱动和回位会打断它" : "A Run holds the robot; RLark's power, driver and home controls interrupt it") : "";
  const stateNote = [held ? "" : robotPowerStateNote(powerNow, zh), runNote, codesNote].filter(Boolean).join(zh ? "；" : "; ");
  const requestView = power.request ? powerRequestText(power.request, zh) : undefined;
  const detailsID = `station-details-${station.metadata.namespace}-${station.metadata.name}`;
  const nameID = `${detailsID}-card-name`;
  const expanderID = `station-expand-${station.metadata.namespace}-${station.metadata.name}`;
  const published = publishedCameras(siteNode?.cameras ?? cameraReport);
  const fetchPictures = admin || guestMediaActive === true;
  const cameraList = !robot
    ? []
    : admin
      ? cameraCells(published, zh, siteDataState !== "unavailable").map((cell) => offline && cell.present !== false ? { ...cell, badge: zh ? "离线" : "Offline", tone: "stopped" as const, age: "—", frames: false, note: undefined, advice: undefined } : cell)
      : guestSnapshotCells(
          published,
          zh,
          fetchPictures && phase === "Bound" && !held,
        );
  const versions = robotVersions(nodeAnnotations, published, zh);
  // The measured rate is painted straight into this node by the stream effect, like the frame-age line.
  const measuredFps = useRef<HTMLSpanElement>(null);
  const online = phase === "Bound" && !held;
  // A robot that is away keeps its place: its tile stands as it does with a picture, saying why there is none.
  const placeholder = held ? (zh ? "归厂商使用" : "Held by its vendor") : online ? undefined : (zh ? "离线" : "Offline");
  // Only a station the plane does not see as Bound gets the recovery line; the facts above it already carry the last
  // report, and the tags carry the tunnel's state.
  const recoveryHint = !online && !retired && !held ? stationRecoveryHint(station, now, zh) : "";
  // A request this page follows wins over an older outstanding one; otherwise the Node's own record is shown so an
  // untracked request is visible to everyone who opens the tile.
  const restartView = restart?.request
    ? restartProgressText(restart.request, zh, restart.observation, now)
    : restart?.outstanding
      ? outstandingRestartText(restart.outstanding, zh)
      : undefined;
  const restartActive = Boolean(restart?.request && restart.request.phase !== "done" && restart.request.phase !== "failed");
  const restartBlocked = restart?.blocked
    || (restartActive ? (zh ? "这次重启还没有结束，等它结束或失败后再提交新的请求" : "This restart has not finished; wait for it to end or fail before asking again") : "");
  const restartPhase = restart?.request?.phase ?? restart?.outstanding?.phase ?? "submitted";
  const restartAlert = restart?.request?.phase === "failed";

  // Manual locate call (rlark.io/robot-call) is orthogonal to desired call mute (rlark.io/robot-call-mute).
  const [callOverride, setCallOverride] = useState<string>();
  const [callPending, setCallPending] = useState(false);
  const [commandReceipt, setCommandReceipt] = useState("");
  const [commandFailed, setCommandFailed] = useState(false);
  const nodeCall = (node?.metadata as { annotations?: Record<string, string> } | undefined)?.annotations?.["rlark.io/robot-call"] ?? "";
  // Ending a repair call writes "true" and then removes it, so the annotation may look unchanged; the repair phase
  // moving on also ends the override, or a later repair call would never show.
  useEffect(() => { setCallOverride(undefined); }, [nodeCall, repair?.phase]);
  const call = callOverride ?? nodeCall;
  // The robot also calls by itself once its repair pipeline gave up; ending the call at RLark (on, then off, which the
  // power service reads as acknowledged) quiets it.
  const repairCalling = repair?.phase === "called";
  const calling = call === "true" || (callOverride === undefined && repairCalling);
  const setCall = async (nextActive: boolean) => {
    setCallPending(true);
    setCommandReceipt("");
    setCommandFailed(false);
    try {
      if (!nextActive && repairCalling && nodeCall !== "true") {
        await stationsApi.setRobotCall(station.metadata.name, station.metadata.namespace, true);
      }
      await stationsApi.setRobotCall(station.metadata.name, station.metadata.namespace, nextActive);
      setCallOverride(nextActive ? "true" : "");
      setCommandReceipt(nextActive ? (zh ? "呼叫已发出" : "Locate call sent") : (zh ? "呼叫已停止" : "Locate call stopped"));
    } catch (reason) {
      setCallOverride(undefined);
      setCommandFailed(true);
      setCommandReceipt((reason as Error).message || (zh ? "呼叫失败" : "Locate call failed"));
    } finally {
      setCallPending(false);
    }
  };
  const toggleCall = () => setCall(!calling);

  // Desired pose (rlark.io/robot-pose=home.<when>) and where the robot is (rlark.io/pose-state, and why not home).
  const [poseDesiredOverride, setPoseDesiredOverride] = useState<string>();
  const [poseDesiredPending, setPoseDesiredPending] = useState(false);
  const nodePoseDesired = robotPoseDesired(labels);
  const desiredPose = desiredPoseView(labels, nodeAnnotations?.["rlark.io/power"], zh);
  useEffect(() => { setPoseDesiredOverride(undefined); }, [nodePoseDesired]);
  const poseDesired = poseDesiredOverride ?? nodePoseDesired;
  const toggleDesiredPose = async () => {
    const next: "" | "home" = poseDesired === "home" ? "" : "home";
    setPoseDesiredPending(true);
    setCommandReceipt("");
    setCommandFailed(false);
    try {
      await stationsApi.setRobotPose(station.metadata.name, station.metadata.namespace, next);
      setPoseDesiredOverride(next);
      setCommandReceipt(next === "home" ? (zh ? "期望回位已保存" : "Desired home saved") : (zh ? "已取消期望回位" : "Desired home cleared"));
    } catch (reason) {
      setPoseDesiredOverride(undefined);
      setCommandFailed(true);
      setCommandReceipt((reason as Error).message || (zh ? "期望姿态保存失败" : "Desired pose was not saved"));
    } finally {
      setPoseDesiredPending(false);
    }
  };

  const onKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    if (event.key !== "Escape" || !expanded) return;
    event.preventDefault();
    onToggle();
  };

  const expander = <button id={expanderID} type="button" className="secondary-button station-expand" aria-expanded={expanded} aria-controls={detailsID} onClick={onToggle}>
    {expanded ? (zh ? "收起详情" : "Collapse details") : (zh ? "展开详情" : "Expand details")}
    <ChevronDown size={14} className={expanded ? "is-open" : ""} aria-hidden="true" />
  </button>;

  if (control) {
    return <article className={`station-control-row${expanded ? " is-expanded" : ""}`} aria-labelledby={nameID} onKeyDown={onKeyDown}>
      <div className="station-control-name">
        <h3 id={nameID}><NodeName node={node} /></h3>
        <small>{zh ? "控制面" : "Control plane"} · UID {shortUID(station.spec.nodeUID)}</small>
      </div>
      <span className={`status ${stationStatusClass(phase)}`}><i />{stationPhaseLabel(phase, zh)}</span>
      {expander}
    </article>;
  }

  // The camera-wall tile: identity and controls live on the picture itself. An alert state (a power fault or
  // e-stop, a failed self-check, or maintenance) rings the tile so a problem reads from across the room. An offline
  // robot's self-check and versions are its last report: they stay readable but grey and raise no alert.
  const tileAlert = (!offline && (powerNow === "fault" || powerNow === "estop" || selfCheck === "failed")) || Boolean(maintenance);
  const lastReport = offline ? " is-muted" : "";
  const overlayTop = (cameraMetrics: RefObject<HTMLSpanElement | null>, cameraVersion?: string) => <>
    <div className="station-tile-overlay is-top">
      <div className="station-tile-top">
        <input type="checkbox" className="station-card-check" aria-label={zh ? `选中 ${station.metadata.name}` : `Select ${station.metadata.name}`} checked={chosen} disabled={chooseDisabled} onChange={(event) => onChoose(event.target.checked)} />
        <div className="station-tile-name">
          <div className="station-tile-title">
            <h3 id={nameID}><NodeName node={node} /></h3>
            <small ref={cameraMetrics} className="station-tile-camera-metrics" title={zh ? "主相机名称、帧龄与取图耗时。帧龄取自相机服务上报或采集时间戳对时，取图耗时由浏览器测量。" : "Main camera name, frame age and fetch time. Frame age comes from the camera service or its capture stamp; fetch time is measured in the browser."} />
            {cameraVersion && <small className="station-tile-camera-metrics">{cameraVersion}</small>}
          </div>
          <small>{machineModel(labels) || siteNode?.declared_type || siteNode?.observed_type || "—"} · <code className="inline-code">UID {shortUID(station.spec.nodeUID)}</code>{siteNode?.clock && <> · <span className={`station-tile-rtt${siteNode.clock.round_trip_ms > 10 ? " is-slow" : ""}`} title={zh ? "管理机经隧道到这台机器人的往返耗时（对时测量，约 30 s 一次）。超过 10 ms 说明链路排队，时钟只测得准到它的一半。" : "Round trip from the management plane to this robot through its tunnel (the clock measurement, about every 30 s). Over 10 ms the link is queued, and the clock is known only to half of it."}>{zh ? "往返" : "RTT"} {siteNode.clock.round_trip_ms < 10 ? siteNode.clock.round_trip_ms.toFixed(1) : Math.round(siteNode.clock.round_trip_ms)} ms</span></>}</small>
          {admin && <RobotHolderSwitch node={{ ...node, metadata: { ...node.metadata, namespace: station.metadata.namespace, labels } } as CRDNode} machine={holderMachine} zh={zh} />}
        </div>
        <small ref={measuredFps} className="station-tile-measured-fps" />
        <span className={`station-tile-phase status ${stationStatusClass(phase)}`}><i />{stationPhaseLabel(phase, zh)}</span>
        <button id={expanderID} type="button" className="station-tile-expand" aria-expanded={expanded} aria-haspopup="dialog" aria-controls={detailsID} aria-label={expanded ? (zh ? "收起详情" : "Collapse details") : (zh ? "展开详情" : "Expand details")} title={expanded ? (zh ? "收起详情" : "Collapse details") : (zh ? "展开详情" : "Expand details")} onClick={onToggle}>
          <span className="station-tile-expand-label">{expanded ? (zh ? "收起" : "Hide") : (zh ? "详情" : "Details")}</span>
          <ChevronDown size={13} className={expanded ? "is-open" : ""} aria-hidden="true" />
        </button>
      </div>
      <div className="station-tile-tags">
        {admission ? <span className={`station-tile-tag is-${admissionStateClass(admission.state)}`} title={admission.reason}>{admissionStateLabel(admission.state, zh)}</span> : null}
        {selfCheck && <span className={`station-tile-tag is-${offline ? "muted" : selfCheck === "failed" ? "alert" : selfCheck === "pending" ? "warning" : "good"}`} title={selfCheckFailures || undefined}>{zh ? "自检" : "Self-check "}{robotSelfCheckLabel(selfCheck, zh)}{selfCheckFailures && `${zh ? "：" : ": "}${selfCheckFailures}`}</span>}
        {maintenance && <span className="station-tile-tag is-warning" title={robotMaintenanceLabel(maintenance, zh)}>{zh ? "维护中" : "Maintenance"}</span>}
        {repairTag && <span className={`station-tile-tag is-${repairTag.tone}`} title={repairTag.title}>{repairTag.text}</span>}
        {siteNode?.identity_verified === "False" && <span className="station-tile-tag is-alert" title={siteNode?.identity_reason}>{zh ? "身份不匹配" : "identity mismatch"}</span>}
        <NetworkBadge state={stationNetworkState(station)} zh={zh} />
        {(versions.driver || versions.cameraDriver) && <span className={`station-tile-tag${lastReport}`} title={zh ? "厂商在机器人上的记录：x86 的整机驱动（发布标签和提交）、Orin 的相机驱动（提交）" : "The vendor's records on the robot: the robot's driver on the x86 (release tag and commit), the cameras' driver on the Orin (commit)"}>
          {[versions.driver && `${zh ? "整机驱动" : "Driver"} ${versions.driver}`, versions.cameraDriver && `${zh ? "相机驱动" : "Camera driver"} ${versions.cameraDriver}`].filter(Boolean).join(" · ")}
        </span>}
        {versions.images && <span className={`station-tile-tag${lastReport}`} title={zh ? "这台机器人的 Pod 在跑的镜像（摘要前 8 位）：RLark 的 s1u-robot 和应用的设备层" : "The images this robot's Pod runs (first 8 digest digits): RLark's s1u-robot and the application's device layer"}>{versions.images}</span>}
        {admin && vendorPage && <a className="station-tile-tag station-tile-vendor" href={vendorPage} target="_blank" rel="noreferrer">{zh ? "厂商页面" : "Vendor page"}<ExternalLink size={11} aria-hidden="true" /></a>}
      </div>
    </div>
  </>;
  // The state and hardware controls sit in a dock under the picture rather than on it, so nothing covers the
  // camera: a quiet status line (desired, then the robot's own actual state, then the request or restart chip)
  // above the functional control groups.
  const powerTone = offline ? "offline"
    : powerNow === "fault" || powerNow === "estop" ? "alert"
    : powerNow === "ready" ? "ready"
      : powerNow === "powered" ? "powered"
        : powerNow === "off" ? "off"
          : powerNow === "unknown" ? "unknown" : "none";
  const poseRobot = { key: `${station.metadata.namespace}/${station.metadata.name}`, node: station.metadata.name, namespace: station.metadata.namespace, labels: placeholder ? {} : labels, powerNote };
  const dock = <footer className="station-tile-dock">
    <div className="station-tile-dock-status" role="group" aria-label={zh ? "运行状态" : "Run state"}>
      <span className="station-tile-pill is-desired">
        <small>{zh ? "期望" : "Desired"}</small>
        <strong>{cardPowerDesired(powerDesired, zh)}</strong>
      </span>
      <span className={`station-tile-pill is-actual is-${powerTone}`}>
        <small>{zh ? "实际" : "Actual"}</small>
        {offline
          ? <strong className="is-muted">{zh ? "离线" : "Offline"}</strong>
          : powerNow
          ? <strong className={powerNow === "off" || powerNow === "unknown" ? "is-muted" : ""}>{cardPowerActual(powerNow, zh)}</strong>
          : <strong className="is-muted">{zh ? "未上报" : "No report"}</strong>}
      </span>
      {headset && headsetView && <span className={`station-tile-pill is-vr is-${headsetView.tone}`} title={`${headset.name} ${headset.serial}`}>
        <small>VR</small><strong>{headset.name || headset.serial}</strong><span>{headsetView.text}</span>
      </span>}
      {admin && !held && <RobotPoseStatus robot={poseRobot} zh={zh} />}
      {desiredPose && !desiredPose.home && <small className="station-tile-desired-pose" role="status" title={desiredPose.text}>{desiredPose.text}</small>}
      {admin && <button type="button" className={`station-tile-action is-call${calling ? " is-active" : ""}`} aria-pressed={calling} disabled={callPending || !online}
        title={calling ? (zh ? "停止呼叫定位，恢复正常灯色" : "Stop locate call") : (zh ? "呼叫机器人：亮红灯并每 10 秒播报本机编号" : "Locate robot: red lamp and voice alert every 10 s")}
        onClick={toggleCall}>{calling ? (zh ? "呼叫中" : "Calling") : (zh ? "呼叫" : "Call")}</button>}
      {rejoinView && <small className={`station-tile-rejoin-status is-${rejoinView.phase}`} role={rejoinView.alert ? "alert" : "status"} title={rejoinView.title}>{rejoinView.text}</small>}
      {restartView && <small className={`station-tile-restart is-${restartPhase}`} role={restartAlert ? "alert" : "status"} title={restartView.title}>{restartView.text}</small>}
      {requestView && <small className={`station-tile-request is-${power.request?.phase}`} role={power.request?.phase === "failed" ? "alert" : "status"} title={requestView.title}>{requestView.text}</small>}
      {commandReceipt && <small className={`station-tile-request${commandFailed ? " is-failed" : ""}`} role={commandFailed ? "alert" : "status"}>{commandReceipt}</small>}
    </div>
    <div className="station-tile-actions">
      {actionGroups.map((group) => <div key={group.key} className={`station-tile-action-group is-${group.key}`} role="group" aria-label={group.label}>
        {group.actions.map(({ action, label }) => {
          const blocked = placeholder ?? robotPowerActionBlocked(action, powerNow, zh);
          return <button key={action} type="button" className="station-tile-action" disabled={restart?.pending || restartActive || Boolean(blocked)}
            title={blocked || robotPowerActionWait(action, zh)} onClick={() => power.press(action, label)}>{label}</button>;
        })}
      </div>)}
      {admin && <div className="station-tile-action-group is-pose" role="group" aria-label={zh ? "回位" : "Home"}>
        <button type="button" className={`station-tile-action${poseDesired === "home" ? " is-active" : ""}`} aria-pressed={poseDesired === "home"} disabled={poseDesiredPending || held || !online}
          title={poseDesired === "home" ? `${desiredPose?.text ?? ""}${zh ? "。点击取消期望回位（允许任意姿势）" : ". Click to allow any pose"}` : (zh ? "点击设为期望回位：RLark 检测到未回位时自动回位" : "Set desired pose to HOME: RLark automatically homes when idle and away")}
          onClick={() => void toggleDesiredPose()}>
          {poseDesired === "home" ? (desiredPose?.short ?? (zh ? "期望回位" : "Want home")) : (zh ? "期望回位" : "Want home")}
        </button>
        <RobotPoseButton robots={[poseRobot]} zh={zh} />
        <RobotStopButton robots={[poseRobot]} zh={zh} disabled={held} />
          <RobotRollCall key={station.spec.nodeUID} node={poseRobot.node} namespace={poseRobot.namespace}
            uid={station.spec.nodeUID} number={labels?.["rlark.io/robot-id"]} powerNote={powerNote} zh={zh}
            blocked={placeholder || restartBlocked || (powerNow !== "ready" ? (zh ? "驱动未就绪" : "Driver not ready") : "")} />
      </div>}
      {guestActions}
      {admin && restart?.available && <div className={`station-tile-action-group is-restart${restartBlocked ? " is-blocked" : ""}`} role="group" aria-label={zh ? "整机" : "Machine"}>
        <button type="button" className="station-tile-action is-restart" disabled={power.pending || restart.pending || Boolean(restartBlocked)}
          title={restartBlocked || (zh ? "写入一次性 Node 标签 rlark.io/restart-request：robot tuner 按节点配置、占用与急停条件执行一次（节点只差 kubelet 重启时只重启 kubelet），结果写进 rlark.io/restart-request-state" : "Writes the one-shot Node label rlark.io/restart-request: the robot tuner runs it once under its node-profile, occupancy and emergency-stop guards (only kubelet when that is all the node profile needs) and records the outcome in rlark.io/restart-request-state")}
          onClick={restart.start}>{restart.pending ? (zh ? "提交中…" : "Requesting…") : (zh ? "整机重启" : "Restart")}</button>
      </div>}
      {stateNote && <small className="station-tile-action-note">{stateNote}</small>}
    </div>
  </footer>;
  return <article className={`station-tile${expanded ? " is-expanded" : ""}${chosen ? " is-selected" : ""}${retired ? " is-retired" : ""}${tileAlert ? " is-alert" : ""}`} aria-labelledby={nameID} onKeyDown={onKeyDown}>
    <CameraWall cells={cameraList} node={station.metadata.name} namespace={station.metadata.namespace} zh={zh} online={online || cameraList.some((cell) => cell.frames || cell.present !== false)} expanded={expanded} liveEnabled={liveEnabled} fps={fps} measuredFps={measuredFps} onZoom={onZoom} versions={versions.cameras}
      allowWhep={admin} mediaClient={mediaClient} nodeUID={nodeUID}
      mediaActive={fetchPictures}
      overlayTop={overlayTop} placeholder={placeholder} />
    {dock}
    <dl className="station-tile-facts">{facts.slice(0, 3).map((fact) => <div key={fact.key}><dt>{fact.label}</dt><dd>{fact.value}</dd></div>)}</dl>
    {admin && (recoveryHint || rejoin.notice || rejoinView) && <div className={`station-tile-recovery${rejoin.notice && !rejoinView ? " is-unavailable" : ""}${rejoinView?.alert ? " is-failed" : ""}`} role="note">
      <small className="station-tile-recovery-note" role={rejoinView?.alert ? "alert" : undefined} aria-live="polite" title={rejoinView?.title}>{rejoinView?.text || rejoin.notice || recoveryHint}</small>
      {recoveryHint && <div className="station-tile-recovery-actions">
        <button type="button" className="station-tile-recheck" disabled={recheck.pending} onClick={recheck.run}>{recheck.pending ? (zh ? "检测中…" : "Checking…") : (zh ? "重新检测" : "Re-check")}</button>
        <button type="button" className="station-tile-recheck station-tile-rejoin" disabled={recheck.pending || rejoin.pending}
          title={rejoin.reason} onClick={rejoin.press}>{rejoin.pending ? (zh ? "接入中…" : "Rejoining…") : (zh ? "重新接入" : "Rejoin")}</button>
        {(rejoin.notice || rejoin.task?.alert) && <button type="button" className="station-tile-recheck station-tile-rejoin-manual" onClick={rejoin.manual}>{zh ? "手动重新接入" : "Manual rejoin"}</button>}
      </div>}
    </div>}
  </article>;
}, (previous, next) => {
  const { power: beforePower, restart: beforeRestart, recheck: beforeRecheck, ...beforeCard } = previous;
  const { power: afterPower, restart: afterRestart, recheck: afterRecheck, ...afterCard } = next;
  return Object.keys(beforeCard).every((key) => {
    const field = key as keyof typeof beforeCard;
    return Object.is(beforeCard[field], afterCard[field]);
  }) && beforePower.pending === afterPower.pending && beforePower.request === afterPower.request
    && beforePower.press === afterPower.press && beforeRecheck.pending === afterRecheck.pending && beforeRecheck.run === afterRecheck.run
    && beforeRestart?.start === afterRestart?.start && beforeRestart?.available === afterRestart?.available
    && beforeRestart?.pending === afterRestart?.pending && beforeRestart?.blocked === afterRestart?.blocked
    && beforeRestart?.request === afterRestart?.request
    && JSON.stringify(beforeRestart?.outstanding) === JSON.stringify(afterRestart?.outstanding)
    && JSON.stringify(beforeRestart?.observation) === JSON.stringify(afterRestart?.observation);
});

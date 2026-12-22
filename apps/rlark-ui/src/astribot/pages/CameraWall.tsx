import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { Camera } from "lucide-react";
import { request } from "../../api";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import { useCameraClock } from "../components/useCameraClock";
import { useCameraMjpegStream, useCameraSnapshots } from "../components/useCameraWallMedia";
import { useStationWhep } from "../components/useStationWhep";
import {
  camerasPath,
  formatCameraMilliseconds,
  type CameraCell,
  type CameraFps,
  type CameraMediaClient,
  type CameraView,
} from "../lib/cameras";
import { cameraTransportPlan, stationWhepEnabled, whepRetryBlocked } from "../lib/cameraWhepPlan";

// A robot's cameras as the tile's media surface: the main view streams at the page's preview rate,
// and the strip of smaller views refreshes a still frame every few seconds. A frame click enlarges
// that camera and never expands the card. The card stops its stream while off screen, hidden,
// offline, or while the detail/zoom dialog is open.
export function CameraWall({
  cells,
  node,
  namespace,
  zh,
  online,
  expanded = false,
  fps,
  measuredFps,
  onZoom,
  overlayTop,
  liveEnabled = true,
  monitor = false,
  placeholder,
  versions = {},
  allowWhep = true,
  mediaClient,
  nodeUID,
  mediaActive = true,
}: {
  cells: CameraCell[];
  // Each camera's version (firmware or USB device release), under its frame age and fetch time.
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
  // Guest operator page client; nodeUID pins those requests to the listed node.
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
  // False keeps the tile from fetching any picture.
  mediaActive?: boolean;
}) {
  const load = mediaClient?.request ?? request;
  const wall = useRef<HTMLDivElement>(null);
  const bigImage = useRef<HTMLImageElement>(null);
  const metrics = useRef<HTMLSpanElement>(null);
  const whepVideo = useRef<HTMLVideoElement>(null);
  const [visible, setVisible] = useState(false);
  const [foreground, setForeground] = useState(!document.hidden);
  const [liveGranted, setLiveGranted] = useState(false);

  const [big, ...small] = cells;
  // Only a camera that has sent a frame can be streamed; detail and zoom dialogs take over.
  const streamView = big?.frames && big.present !== false ? big.view : undefined;
  const whepOn = allowWhep && stationWhepEnabled(node);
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

  // With WHEP on, MJPEG starts only after a technical failure and when this scheduler grants a slot.
  const whepQueued =
    whepOn &&
    previewActive &&
    streamView !== undefined &&
    !whepGranted &&
    whepPhase !== "mjpeg" &&
    !whepRetryBlocked(whepPhase);
  const whepPlaying = whepGranted && whepPhase === "playing";
  const whepTransport = whepOn
    ? cameraTransportPlan({
        whepEnabled: true,
        phase: whepQueued ? "rate-limited" : whepPhase,
        mjpegGranted: liveGranted,
      })
    : undefined;
  const mjpegWanted = whepOn ? Boolean(wantsLive && whepTransport?.requestMjpeg) : wantsLive;
  const streaming = mjpegWanted && liveGranted;
  const cameraClock = useCameraClock(node, namespace, mediaActive && streaming, {
    requestJson: mediaClient?.requestJson,
    path: camerasPath(node, namespace, nodeUID),
    cacheKey: nodeUID ? `${namespace}/${node}/${nodeUID}` : undefined,
  });
  const stripKey =
    !mediaActive || monitor
      ? ""
      : small
          .filter((cell) => cell.frames)
          .map((cell) => cell.view)
          .join(",");
  const snapshotMain = !mediaActive
    ? undefined
    : whepOn
      ? whepTransport?.requestSnapshot
        ? streamView
        : undefined
      : !streaming && streamView;
  const snapshotKey = [snapshotMain, stripKey].filter(Boolean).join(",");

  useEffect(() => {
    const visibility = () => setForeground(!document.hidden);
    document.addEventListener("visibilitychange", visibility);
    return () => document.removeEventListener("visibilitychange", visibility);
  }, []);

  useEffect(() => {
    if (!wantsLive) return;
    if (
      whepOn &&
      !cameraTransportPlan({ whepEnabled: true, phase: whepPhase, mjpegGranted: false })
        .requestMjpeg
    ) {
      return;
    }
    return cameraMediaScheduler.acquire(leaseID, "card", setLiveGranted);
  }, [leaseID, wantsLive, whepOn, whepPhase]);

  useEffect(() => {
    const element = wall.current;
    if (!element) return;
    const observer = new IntersectionObserver(
      (entries) => setVisible(entries.some((entry) => entry.isIntersecting)),
      { rootMargin: "0px" },
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const { frames, keepShot } = useCameraSnapshots({
    cells,
    node,
    namespace,
    nodeUID,
    previewActive,
    snapshotKey,
    load,
  });

  const hasLiveFrame = useCameraMjpegStream({
    streaming,
    node,
    namespace,
    streamView,
    bigName: big?.name,
    fps,
    zh,
    nodeUID,
    load,
    bigImage,
    metrics,
    measuredFps,
    cameraClock,
    keepShot,
  });

  // A card that does not stream says so, and why, where a streaming one shows its rate.
  useEffect(() => {
    const label = measuredFps.current;
    if (streaming || !label) return;
    const snapshots = mediaActive && online && streamView && !whepPlaying;
    label.textContent = snapshots ? (zh ? "抽帧" : "Snapshots") : "";
    label.title = !snapshots
      ? ""
      : !liveEnabled
        ? zh
          ? "页面选了省流抽帧，每几秒一帧"
          : "The page is set to snapshots: a frame every few seconds"
        : zh
          ? "实时流已到页面设置的最大路数，每几秒一帧；点画面右下角可让它开流"
          : "The page's live-stream maximum is in use: a frame every few seconds; click the picture's lower right corner to stream it";
  }, [
    streaming,
    node,
    namespace,
    online,
    streamView,
    whepPlaying,
    liveEnabled,
    mediaActive,
    fps,
    zh,
    measuredFps,
  ]);

  const pin = () => {
    for (const activeID of cameraMediaScheduler.getStats().activeIds) {
      if (activeID !== leaseID && activeID.startsWith("card:")) {
        cameraMediaScheduler.promote(activeID, "card");
      }
    }
    cameraMediaScheduler.promote(leaseID, "pinned");
  };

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
    ]
      .filter(Boolean)
      .join(" · ");
  };

  const renderMainFallback = () => {
    if (!big || big.present === false) return null;
    if (whepPhase === "unauthorized") {
      return (
        <span className="status status-stopped">
          <i />
          {zh ? "无权查看" : "Not authorized"}
        </span>
      );
    }
    if (whepPlaying || (streaming && hasLiveFrame)) return null;
    if (!placeholder && frames[big.view]) {
      return <img src={frames[big.view]?.url} alt="" />;
    }
    if (placeholder) {
      return <span className="station-tile-placeholder">{placeholder}</span>;
    }
    if (big.tone === "failed") {
      return (
        <span className="station-tile-placeholder">
          {big.name} · {big.badge}
        </span>
      );
    }
    return <Camera size={22} aria-hidden="true" />;
  };

  const showPinButton = (!whepOn || whepPhase === "mjpeg") && wantsLive && !liveGranted;
  const showSnapshotBadge =
    !showPinButton &&
    previewActive &&
    ((!liveEnabled && mediaActive) ||
      (whepOn && liveEnabled && (whepQueued || whepPhase === "rate-limited")));

  return (
    <div ref={wall} className="station-tile-media" role="group" aria-label={zh ? "相机" : "Cameras"}>
      <div className="station-tile-main">
        {big ? (
          <button
            type="button"
            className={`station-camera is-big${big.present === false ? " is-missing" : ""}`}
            onClick={(event) => onZoom(big.view, event.currentTarget)}
            aria-haspopup="dialog"
            aria-label={`${big.name} · ${big.badge}`}
            title={bigTitle}
          >
            <span className={`station-camera-frame is-${big.tone}`}>
              {big.present === false ? (
                <span aria-hidden="true">—</span>
              ) : (
                <>
                  {whepOn && (
                    <video
                      ref={whepVideo}
                      autoPlay
                      playsInline
                      muted
                      hidden={!whepPlaying}
                      style={
                        whepPlaying
                          ? { display: "block", width: "100%", height: "100%", objectFit: "contain" }
                          : undefined
                      }
                    />
                  )}
                  {renderMainFallback()}
                  <img ref={bigImage} alt="" hidden={!streaming || !hasLiveFrame} />
                </>
              )}
            </span>
          </button>
        ) : (
          <div className="station-camera is-big is-empty" aria-hidden="true">
            <span className="station-camera-frame">
              <Camera size={22} aria-hidden="true" />
            </span>
          </div>
        )}
        {overlayTop?.(metrics, big && versions[big.view])}
        {showPinButton && (
          <button type="button" className="station-camera-pin" onClick={pin}>
            {zh ? "抽帧预览 · 点击开流" : "Snapshots · Click for live"}
          </button>
        )}
        {showSnapshotBadge && (
          <span className="station-camera-pin">{zh ? "抽帧预览" : "Snapshots"}</span>
        )}
      </div>
      {!monitor && small.length > 0 && (
        <div
          className="station-tile-strip"
          role="group"
          aria-label={zh ? "其余相机" : "Other cameras"}
        >
          {small.map((cell) => {
            const cellTitle = [
              cell.badge,
              metricsFor(cell),
              versions[cell.view],
              cell.note,
              cell.advice,
            ]
              .filter(Boolean)
              .join(" · ");
            return (
              <button
                key={cell.view}
                type="button"
                className={`station-camera${cell.present === false ? " is-missing" : ""}`}
                onClick={(event) => onZoom(cell.view, event.currentTarget)}
                aria-haspopup="dialog"
                aria-label={`${cell.name} · ${cell.badge}`}
                title={cellTitle}
              >
                <span className={`station-camera-frame is-${cell.tone}`}>
                  {!placeholder && frames[cell.view] ? (
                    <img src={frames[cell.view]?.url} alt="" />
                  ) : cell.present === false ? (
                    <span aria-hidden="true">—</span>
                  ) : (
                    <Camera size={16} aria-hidden="true" />
                  )}
                </span>
                {cell.present !== false && !placeholder && (
                  <small className="station-camera-metrics">
                    <span>{metricsFor(cell)}</span>
                    {versions[cell.view] && <span>{versions[cell.view]}</span>}
                  </small>
                )}
                <span className="station-camera-caption">
                  <strong>{cell.name}</strong>
                  <span className={`station-camera-state is-${cell.tone}`}>
                    <i />
                    {cell.badge}
                  </span>
                </span>
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

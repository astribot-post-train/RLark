import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { Camera } from "lucide-react";
import { request } from "../../api";
import { useCameraTransport, usePageForeground } from "../components/useCameraTransport";
import { useCameraMjpegStream } from "../components/useCameraMjpegStream";
import { useCameraSnapshots } from "../components/useCameraSnapshots";
import { bilingual } from "../i18n";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import type { CameraCell, CameraFps, CameraMediaClient, CameraView } from "../lib/cameras";
import type { CameraSnapshot } from "../lib/cameraPreview";
import type { WhepUiPhase } from "../lib/cameraWhepPlan";
import { CameraStrip } from "./CameraStrip";

function useOnScreen(element: RefObject<HTMLElement | null>) {
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    const observer = new IntersectionObserver(
      (entries) => setVisible(entries.some((entry) => entry.isIntersecting)),
      { rootMargin: "0px" },
    );
    observer.observe(element.current!);
    return () => observer.disconnect();
  }, [element]);
  return visible;
}

function snapshotReason(liveEnabled: boolean, zh: boolean) {
  const t = bilingual(zh);
  return liveEnabled
    ? t(
        "实时流已到页面设置的最大路数，每几秒一帧；点画面右下角可让它开流",
        "The page's live-stream maximum is in use: a frame every few seconds; click the picture's lower right corner to stream it",
      )
    : t(
        "页面选了省流抽帧，每几秒一帧",
        "The page is set to snapshots: a frame every few seconds",
      );
}

// Streams this card first: other cards give their live slots up, and it outranks them from now on.
function pinCard(leaseID: string) {
  for (const activeID of cameraMediaScheduler.getStats().activeIds) {
    if (activeID !== leaseID && activeID.startsWith("card:")) {
      cameraMediaScheduler.promote(activeID, "card");
    }
  }
  cameraMediaScheduler.promote(leaseID, "pinned");
}

// What the main view shows while neither stream has a picture.
function MainFallback({
  cell,
  shot,
  whepPhase,
  placeholder,
  zh,
}: {
  cell: CameraCell;
  shot?: CameraSnapshot;
  whepPhase: WhepUiPhase;
  placeholder?: string;
  zh: boolean;
}) {
  if (whepPhase === "unauthorized") {
    return (
      <span className="status status-stopped">
        <i />
        {bilingual(zh)("无权查看", "Not authorized")}
      </span>
    );
  }
  if (placeholder) return <span className="station-tile-placeholder">{placeholder}</span>;
  if (shot) return <img src={shot.url} alt="" />;
  if (cell.tone === "failed") {
    return (
      <span className="station-tile-placeholder">
        {cell.name} · {cell.badge}
      </span>
    );
  }
  return <Camera size={22} aria-hidden="true" />;
}

function MainCamera({
  big,
  shot,
  transport: { whepOn, whepPlaying, whepPhase },
  whepVideo,
  mjpegPlaying,
  mjpegImage,
  placeholder,
  zh,
  onZoom,
}: {
  big: CameraCell;
  shot?: CameraSnapshot;
  transport: ReturnType<typeof useCameraTransport>;
  whepVideo: RefObject<HTMLVideoElement | null>;
  mjpegPlaying: boolean;
  mjpegImage: RefObject<HTMLImageElement | null>;
  placeholder?: string;
  zh: boolean;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
}) {
  const present = big.present !== false;
  const playing = whepPlaying || mjpegPlaying;
  return (
    <button
      type="button"
      className={`station-camera is-big${present ? "" : " is-missing"}`}
      onClick={(event) => onZoom(big.view, event.currentTarget)}
      aria-haspopup="dialog"
      aria-label={`${big.name} · ${big.badge}`}
      title={[big.badge, big.note, big.advice].filter(Boolean).join(" · ")}
    >
      <span className={`station-camera-frame is-${big.tone}`}>
        {!present && <span aria-hidden="true">—</span>}
        {present && whepOn && (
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
        {present && (whepPhase === "unauthorized" || !playing) && (
          <MainFallback cell={big} shot={shot} whepPhase={whepPhase} placeholder={placeholder} zh={zh} />
        )}
        {present && <img ref={mjpegImage} alt="" hidden={!mjpegPlaying} />}
      </span>
    </button>
  );
}

type CameraWallProps = {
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
};

// Runs a card's pictures: the main camera's stream or still frames, the strip's still frames, and the rate label.
function useCardMedia({
  cells,
  node,
  namespace,
  zh,
  online,
  expanded = false,
  fps,
  measuredFps,
  liveEnabled = true,
  monitor = false,
  allowWhep = true,
  mediaClient,
  nodeUID,
  mediaActive = true,
}: CameraWallProps) {
  const load = mediaClient?.request ?? request;
  const wall = useRef<HTMLDivElement>(null);
  const bigImage = useRef<HTMLImageElement>(null);
  const metrics = useRef<HTMLSpanElement>(null);
  const whepVideo = useRef<HTMLVideoElement>(null);
  const visible = useOnScreen(wall);
  const foreground = usePageForeground();

  const [big, ...small] = cells;
  // Only a camera that has sent a frame can be streamed; detail and zoom dialogs take over.
  const streamView = big?.frames && big.present !== false ? big.view : undefined;
  const leaseID = `${monitor ? "wall" : "card"}:${namespace}/${node}`;
  const previewActive = visible && foreground && !expanded && online;
  const wantsLive = mediaActive && previewActive && liveEnabled && streamView !== undefined;
  const transport = useCameraTransport(whepVideo, {
    leaseID, priority: "card", node, namespace, view: streamView, fps, nodeUID, mediaClient, allowWhep,
    whepWanted: wantsLive,
    mjpegWanted: wantsLive,
    showing: previewActive && streamView !== undefined,
  });

  const { whepOn, whepPhase, whepPlaying, streaming, cameraClock } = transport;
  const mainNeedsStill = whepOn ? transport.whepNeedsStill : !streaming;
  const stripViews = monitor ? [] : small.filter((cell) => cell.frames).map((cell) => cell.view);
  const snapshotViews = [mainNeedsStill && streamView, ...stripViews].filter(Boolean);
  const { frames, keepShot } = useCameraSnapshots({
    cells, node, namespace, nodeUID, previewActive, load,
    snapshotKey: mediaActive ? snapshotViews.join(",") : "",
  });
  const hasLiveFrame = useCameraMjpegStream({
    streaming, node, namespace, streamView, bigName: big?.name, fps, zh, nodeUID, load,
    bigImage, metrics, measuredFps, cameraClock, keepShot,
  });

  // A card that does not stream says so, and why, where a streaming one shows its rate.
  useEffect(() => {
    const label = measuredFps.current;
    if (streaming || !label) return;
    const snapshots = mediaActive && online && streamView && !whepPlaying;
    label.textContent = snapshots ? (zh ? "抽帧" : "Snapshots") : "";
    label.title = snapshots ? snapshotReason(liveEnabled, zh) : "";
  }, [streaming, node, namespace, online, streamView, whepPlaying, liveEnabled, mediaActive, fps, zh, measuredFps]);

  const waitsForSlot = (!whepOn || whepPhase === "mjpeg") && wantsLive && !transport.liveGranted;
  const waitsForWhep = whepOn && (transport.whepQueued || whepPhase === "rate-limited");
  const stillsOnly = previewActive && (liveEnabled ? waitsForWhep : mediaActive);
  return {
    big, small, leaseID, wall, bigImage, metrics, whepVideo, transport, frames,
    mjpegPlaying: streaming && hasLiveFrame,
    waitsForSlot,
    stillsOnly: stillsOnly && !waitsForSlot,
  };
}

// A robot's cameras as the tile's media surface: the main view streams at the page's preview rate,
// and the strip of smaller views refreshes a still frame every few seconds. A frame click enlarges
// that camera and never expands the card. The card stops its stream while off screen, hidden,
// offline, or while the detail/zoom dialog is open.
export function CameraWall(props: CameraWallProps) {
  const { zh, monitor, placeholder, versions = {}, onZoom, overlayTop } = props;
  const t = bilingual(zh);
  const media = useCardMedia(props);
  const { big, small, frames } = media;
  return (
    <div ref={media.wall} className="station-tile-media" role="group" aria-label={t("相机", "Cameras")}>
      <div className="station-tile-main">
        {big ? (
          <MainCamera
            big={big}
            shot={frames[big.view]}
            transport={media.transport}
            whepVideo={media.whepVideo}
            mjpegPlaying={media.mjpegPlaying}
            mjpegImage={media.bigImage}
            placeholder={placeholder}
            zh={zh}
            onZoom={onZoom}
          />
        ) : (
          <div className="station-camera is-big is-empty" aria-hidden="true">
            <span className="station-camera-frame">
              <Camera size={22} aria-hidden="true" />
            </span>
          </div>
        )}
        {overlayTop?.(media.metrics, big && versions[big.view])}
        {media.waitsForSlot && (
          <button type="button" className="station-camera-pin" onClick={() => pinCard(media.leaseID)}>
            {t("抽帧预览 · 点击开流", "Snapshots · Click for live")}
          </button>
        )}
        {media.stillsOnly && <span className="station-camera-pin">{t("抽帧预览", "Snapshots")}</span>}
      </div>
      {!monitor && small.length > 0 && (
        <CameraStrip
          cells={small}
          frames={frames}
          versions={versions}
          covered={Boolean(placeholder)}
          zh={zh}
          onZoom={onZoom}
        />
      )}
    </div>
  );
}

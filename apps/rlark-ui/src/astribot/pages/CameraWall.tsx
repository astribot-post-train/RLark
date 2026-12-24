import type { ReactNode, RefObject } from "react";
import { Camera } from "lucide-react";
import { StatusPill } from "../components/StatusPill";
import { useCardMedia, type CardMediaOptions } from "../components/useCardMedia";
import type { useCameraTransport } from "../components/useCameraTransport";
import { bilingual } from "../i18n";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import type { CameraCell, CameraView } from "../lib/cameras";
import type { CameraSnapshot } from "../lib/cameraPreview";
import type { WhepUiPhase } from "../lib/cameraWhepPlan";
import { CameraStrip } from "./CameraStrip";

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
    return <StatusPill tone="status-stopped">{bilingual(zh)("无权查看", "Not authorized")}</StatusPill>;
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

type CameraWallProps = CardMediaOptions & {
  // Each camera's version (firmware or USB device release), under its frame age and fetch time.
  versions?: Partial<Record<CameraView, string>>;
  // What stands in the picture's place while there is none to show: why.
  placeholder?: string;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
  // Drawn over the main picture with the places its frame age and its rate are written to, and its camera's version.
  overlayTop?: (
    labels: Pick<ReturnType<typeof useCardMedia>, "metrics" | "measuredFps">,
    version?: string,
  ) => ReactNode;
};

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
        {overlayTop?.(media, big && versions[big.view])}
        {media.snapshotsBadge === "pin" && (
          <button type="button" className="station-camera-pin" onClick={() => pinCard(media.leaseID)}>
            {t("抽帧预览 · 点击开流", "Snapshots · Click for live")}
          </button>
        )}
        {media.snapshotsBadge === "note" && <span className="station-camera-pin">{t("抽帧预览", "Snapshots")}</span>}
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

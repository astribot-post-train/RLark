import { useEffect, useRef, type RefObject } from "react";
import { Camera } from "lucide-react";
import { CameraStill } from "../components/CameraStill";
import { useCameraStill, type CameraStillSource } from "../components/useCameraStill";
import { useCameraVideo, videoEndReason } from "../components/useCameraVideo";
import { bilingual } from "../i18n";
import { CAMERA_VIEWS, type CameraCell, type CameraView } from "../lib/cameras";

type Canvases = Partial<Record<CameraView, HTMLCanvasElement | null>>;

// Draws each view's quarter of the robot's 2 x 2 video onto that view's canvas, frame by frame while it is live.
function useQuarters(wall: RefObject<HTMLVideoElement | null>, canvases: RefObject<Canvases>, live: boolean) {
  useEffect(() => {
    if (!live) return;
    const video = wall.current!;
    let request = 0;
    const draw = () => {
      const width = video.videoWidth / 2;
      const height = video.videoHeight / 2;
      CAMERA_VIEWS.forEach((view, index) => {
        const canvas = canvases.current[view];
        if (!canvas) return;
        canvas.width = width;
        canvas.height = height;
        const [x, y] = [(index % 2) * width, Math.floor(index / 2) * height];
        canvas.getContext("2d")!.drawImage(video, x, y, width, height, 0, 0, width, height);
      });
      request = video.requestVideoFrameCallback(draw);
    };
    request = video.requestVideoFrameCallback(draw);
    return () => video.cancelVideoFrameCallback(request);
  }, [wall, canvases, live]);
}

function StripCamera({
  cell,
  source,
  live,
  stills,
  reason,
  canvases,
  version,
  covered,
  zh,
  onZoom,
}: {
  cell: CameraCell;
  source: Omit<CameraStillSource, "view">;
  // The robot's video has a picture, which this view's canvas shows its quarter of.
  live: boolean;
  // Stills stand in: the card does not stream, or its video ended.
  stills: boolean;
  reason: string;
  canvases: RefObject<Canvases>;
  version?: string;
  // The tile says why it has no picture, so none is shown here either.
  covered: boolean;
  zh: boolean;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
}) {
  const present = cell.present !== false;
  const pictured = present && cell.frames && !covered;
  const still = useCameraStill({ ...source, view: cell.view }, pictured && stills);
  const blank = present ? <Camera size={16} aria-hidden="true" /> : <span aria-hidden="true">—</span>;
  return (
    <button
      type="button"
      className={`station-camera${present ? "" : " is-missing"}`}
      onClick={(event) => onZoom(cell.view, event.currentTarget)}
      aria-haspopup="dialog"
      aria-label={`${cell.name} · ${cell.badge}`}
      title={[cell.badge, reason, version, cell.note, cell.advice].filter(Boolean).join(" · ")}
    >
      <span className={`station-camera-frame is-${cell.tone}`}>
        <canvas
          ref={(canvas) => { canvases.current[cell.view] = canvas; }}
          hidden={!pictured || !live}
        />
        {!(pictured && live) && <CameraStill still={still} zh={zh}>{blank}</CameraStill>}
      </span>
      {pictured && version && <small className="station-camera-metrics">{version}</small>}
      <span className="station-camera-caption">
        <strong>{cell.name}</strong>
        <span className={`station-camera-state is-${cell.tone}`}>
          <i />
          {cell.badge}
        </span>
      </span>
    </button>
  );
}

// The smaller views under a card's main camera. They share one video, the robot's four cameras in one picture, so a
// card takes two streams and not four.
export function CameraStrip({
  cells,
  source,
  showing,
  streaming,
  versions,
  covered,
  zh,
  onZoom,
}: {
  cells: CameraCell[];
  source: Omit<CameraStillSource, "view">;
  // The card is on screen and may show pictures; streaming, that they are video.
  showing: boolean;
  streaming: boolean;
  versions: Partial<Record<CameraView, string>>;
  covered: boolean;
  zh: boolean;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
}) {
  const wall = useRef<HTMLVideoElement>(null);
  const canvases = useRef<Canvases>({});
  const { node, namespace } = source;
  const state = useCameraVideo(wall, { node, namespace, view: "wall", quality: "small", paused: !streaming });
  const live = state.phase === "playing" || state.phase === "waiting";
  useQuarters(wall, canvases, live);
  return (
    <div className="station-tile-strip" role="group" aria-label={bilingual(zh)("其余相机", "Other cameras")}>
      <video ref={wall} className="station-strip-source" muted playsInline aria-hidden="true" />
      {cells.map((cell) => (
        <StripCamera
          key={cell.view}
          cell={cell}
          source={source}
          live={live}
          stills={showing && (!streaming || state.phase === "ended")}
          reason={videoEndReason(state, zh)}
          canvases={canvases}
          version={versions[cell.view]}
          covered={covered}
          zh={zh}
          onZoom={onZoom}
        />
      ))}
    </div>
  );
}

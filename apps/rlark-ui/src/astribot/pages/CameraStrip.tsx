import { Camera } from "lucide-react";
import type { CameraSnapshot } from "../components/useCameraWallMedia";
import { bilingual } from "../i18n";
import { formatCameraMilliseconds, type CameraCell, type CameraView } from "../lib/cameras";

function snapshotMetrics(shot: CameraSnapshot | undefined, zh: boolean) {
  const t = bilingual(zh);
  const stale = shot && ((shot.age ?? 0) >= 5 || performance.now() - shot.receivedAt >= 10000);
  const age = formatCameraMilliseconds(shot?.age === undefined ? undefined : shot.age * 1000);
  return [
    `${t("帧龄", "Frame age")} ${age}`,
    `${t("取图", "Fetch")} ${formatCameraMilliseconds(shot?.fetchMs)}`,
    stale && t("画面已过期", "Stale frame"),
  ]
    .filter(Boolean)
    .join(" · ");
}

function StripCamera({
  cell,
  shot,
  version,
  covered,
  zh,
  onZoom,
}: {
  cell: CameraCell;
  shot?: CameraSnapshot;
  version?: string;
  // The tile says why it has no picture, so none is shown here either.
  covered: boolean;
  zh: boolean;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
}) {
  const present = cell.present !== false;
  const metrics = present ? snapshotMetrics(shot, zh) : "";
  const picture = () => {
    if (!covered && shot) return <img src={shot.url} alt="" />;
    return present ? <Camera size={16} aria-hidden="true" /> : <span aria-hidden="true">—</span>;
  };
  return (
    <button
      type="button"
      className={`station-camera${present ? "" : " is-missing"}`}
      onClick={(event) => onZoom(cell.view, event.currentTarget)}
      aria-haspopup="dialog"
      aria-label={`${cell.name} · ${cell.badge}`}
      title={[cell.badge, metrics, version, cell.note, cell.advice].filter(Boolean).join(" · ")}
    >
      <span className={`station-camera-frame is-${cell.tone}`}>{picture()}</span>
      {present && !covered && (
        <small className="station-camera-metrics">
          <span>{metrics}</span>
          {version && <span>{version}</span>}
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
}

// The smaller views under a card's main camera, each a still frame refreshed every few seconds.
export function CameraStrip({
  cells,
  frames,
  versions,
  covered,
  zh,
  onZoom,
}: {
  cells: CameraCell[];
  frames: Partial<Record<CameraView, CameraSnapshot>>;
  versions: Partial<Record<CameraView, string>>;
  covered: boolean;
  zh: boolean;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
}) {
  return (
    <div className="station-tile-strip" role="group" aria-label={bilingual(zh)("其余相机", "Other cameras")}>
      {cells.map((cell) => (
        <StripCamera
          key={cell.view}
          cell={cell}
          shot={frames[cell.view]}
          version={versions[cell.view]}
          covered={covered}
          zh={zh}
          onZoom={onZoom}
        />
      ))}
    </div>
  );
}

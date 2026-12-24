import { useEffect, useRef } from "react";
import { Camera } from "lucide-react";
import { CameraStill } from "../components/CameraStill";
import { CameraVideo } from "../components/CameraVideo";
import { useCameraStill, type CameraStillSource } from "../components/useCameraStill";
import { useWatched } from "../components/useWatched";
import { bilingual } from "../i18n";
import type { CameraCell, CameraMediaClient, CameraView } from "../lib/cameras";
import "./CameraPreviewDialog.css";

function DialogBlank({ text }: { text: string }) {
  return (
    <div className="station-camera-dialog-blank">
      <Camera size={28} aria-hidden="true" />
      <span>{text}</span>
    </div>
  );
}

// The guest operator page's enlarged camera: stills, and only of a camera that has sent one.
function GuestPicture({ source, cell, zh }: { source: CameraStillSource; cell?: CameraCell; zh: boolean }) {
  const frame = useRef<HTMLDivElement>(null);
  const watched = useWatched(frame);
  const still = useCameraStill(source, watched && Boolean(cell?.frames));
  return (
    <div ref={frame} className="station-camera-dialog-frame">
      <CameraStill still={still} alt={cell?.name ?? source.view} zh={zh}>
        <DialogBlank text={bilingual(zh)("等待画面", "Waiting for a frame")} />
      </CameraStill>
    </div>
  );
}

type CameraPreviewDialogProps = {
  node: string;
  namespace: string;
  view: CameraView;
  cell?: CameraCell;
  zh: boolean;
  onDismiss: () => void;
  // Given by the guest operator page, which has stills and no video.
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
};

// The selected camera enlarged, in high definition where the relay gives it.
export function CameraPreviewDialog({
  node,
  namespace,
  view,
  cell,
  zh,
  onDismiss,
  mediaClient,
  nodeUID,
}: CameraPreviewDialogProps) {
  const t = bilingual(zh);
  const dialog = useRef<HTMLDialogElement>(null);
  const rate = useRef<HTMLElement>(null);
  const present = cell?.present !== false;

  const dismiss = useRef(onDismiss);
  dismiss.current = onDismiss;
  useEffect(() => {
    const element = dialog.current!;
    if (!element.open) element.showModal();
    const closed = () => dismiss.current();
    element.addEventListener("close", closed);
    return () => element.removeEventListener("close", closed);
  }, []);

  const picture = () => {
    if (!present) {
      return (
        <div className="station-camera-dialog-frame">
          <DialogBlank text={t("这台机器人没有安装此相机", "This camera is not fitted")} />
        </div>
      );
    }
    if (mediaClient) return <GuestPicture source={{ node, namespace, view, mediaClient, nodeUID }} cell={cell} zh={zh} />;
    return (
      <div className="station-camera-dialog-frame">
        <CameraVideo node={node} namespace={namespace} view={view} quality="hd" rate={rate} zh={zh} />
      </div>
    );
  };

  const identity = mediaClient ? [namespace, node, nodeUID].filter(Boolean).join(" · ") : node;
  return (
    <dialog ref={dialog} className="station-camera-dialog" aria-labelledby="station-camera-dialog-title">
      <header className="station-camera-dialog-head">
        <div>
          <span className="station-camera-dialog-eyebrow">{identity}</span>
          <h3 id="station-camera-dialog-title">{`${cell?.name ?? view} · ${t("相机", "Camera")}`}</h3>
        </div>
        <button
          type="button"
          className="secondary-button station-camera-dialog-close"
          onClick={() => dialog.current?.close()}
          aria-label={t("关闭", "Close")}
          autoFocus
        >
          ×
        </button>
      </header>
      {picture()}
      <footer className="station-camera-dialog-foot">
        {cell && present && <span className={`status status-${cell.tone}`}><i />{cell.badge}</span>}
        <small ref={rate} className="station-preview-actual-fps" />
        {cell?.note && <small>{cell.note}</small>}
        {cell?.advice && <small>{cell.advice}</small>}
      </footer>
      <div className="station-toast-host" aria-live="polite" />
    </dialog>
  );
}

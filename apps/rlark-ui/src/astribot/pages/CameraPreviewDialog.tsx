import { useEffect, useRef, type RefObject } from "react";
import { Camera } from "lucide-react";
import { request } from "../../api";
import { useCameraDialogMedia, type PreviewShot } from "../components/useCameraDialogMedia";
import { useCameraTransport, usePageForeground } from "../components/useCameraTransport";
import { bilingual } from "../i18n";
import type { CameraCell, CameraFps, CameraMediaClient, CameraView } from "../lib/cameras";
import type { WhepUiPhase } from "../lib/cameraWhepPlan";
import "./CameraPreviewDialog.css";

function PreviewFrame({
  whepOn,
  whepPlaying,
  whepPhase,
  whepVideo,
  cell,
  view,
  frame,
  zh,
  onLoad,
}: {
  whepOn: boolean;
  whepPlaying: boolean;
  whepPhase: WhepUiPhase;
  whepVideo: RefObject<HTMLVideoElement | null>;
  cell?: CameraCell;
  view: CameraView;
  frame?: PreviewShot;
  zh: boolean;
  onLoad: (image: HTMLImageElement, shown: PreviewShot) => void;
}) {
  const t = bilingual(zh);
  const present = cell?.present !== false;
  const picture = () => {
    if (whepPhase === "unauthorized") {
      return (
        <div className="station-camera-dialog-blank">
          <span className="status status-stopped"><i />{t("无权查看", "Not authorized")}</span>
        </div>
      );
    }
    if (frame) {
      return <img src={frame.url} alt={cell?.name ?? view} onLoad={(event) => onLoad(event.currentTarget, frame)} />;
    }
    return (
      <div className="station-camera-dialog-blank">
        <Camera size={28} aria-hidden="true" />
        <span>
          {present
            ? t("等待画面", "Waiting for a frame")
            : t("这台机器人没有安装此相机", "This camera is not fitted")}
        </span>
      </div>
    );
  };
  return (
    <div className="station-camera-dialog-frame">
      {whepOn && present && <video ref={whepVideo} autoPlay playsInline muted hidden={!whepPlaying} />}
      {!whepPlaying && picture()}
    </div>
  );
}

function PreviewFooter({
  cell,
  media: { actualFps, latency, reconnecting, refusal },
  zh,
}: {
  cell?: CameraCell;
  media: ReturnType<typeof useCameraDialogMedia>;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const present = cell?.present !== false;
  return (
    <footer className="station-camera-dialog-foot">
      {cell && present && <span className={`status status-${cell.tone}`}><i />{cell.badge}</span>}
      {present && (
        <small className="station-preview-actual-fps">
          {t("实测", "Measured")} {actualFps === null ? "—" : `${actualFps.toFixed(1)} FPS`}
        </small>
      )}
      {present && (
        <small
          className="station-preview-latency"
          title={t(
            "从 ROS 采集时间戳到浏览器绘制机会的估算。± 为浏览器对时误差。",
            "Estimate from ROS capture time to the browser paint opportunity. ± is the browser clock uncertainty.",
          )}
        >
          {t("端到端延迟", "End-to-end latency")}{" "}
          {latency ? `≈ ${Math.round(latency.elapsedMs)} ms (±${Math.ceil(latency.uncertaintyMs)} ms)` : "—"}
        </small>
      )}
      {reconnecting && (
        <small role="status">
          {t("视频流中断，正在重连", "Stream interrupted, reconnecting")}
          {refusal && ` · ${refusal}`}
        </small>
      )}
      {cell?.note && <small>{cell.note}</small>}
      {cell?.advice && <small>{cell.advice}</small>}
    </footer>
  );
}

type CameraPreviewDialogProps = {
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
};

// Open a single stream for the selected camera at the page's preview rate. A page with its own media client and no
// WHEP (the guest operator page) gets still frames only, and only of a camera that has sent one.
export function CameraPreviewDialog({
  node,
  namespace,
  view,
  cell,
  zh,
  fps,
  onDismiss,
  allowWhep = true,
  mediaClient,
  nodeUID,
}: CameraPreviewDialogProps) {
  const t = bilingual(zh);
  const dialog = useRef<HTMLDialogElement>(null);
  const whepVideo = useRef<HTMLVideoElement>(null);
  const foreground = usePageForeground();
  const present = cell?.present !== false;
  const fetchable = present && (!mediaClient || Boolean(cell?.frames));
  const stillsOnly = Boolean(mediaClient && !allowWhep);

  const transport = useCameraTransport(whepVideo, {
    leaseID: `dialog:${namespace}/${node}/${view}`,
    priority: "dialog",
    node,
    namespace,
    view,
    fps,
    nodeUID,
    mediaClient,
    allowWhep,
    whepWanted: foreground && present,
    mjpegWanted: fetchable && !stillsOnly,
    showing: true,
  });
  const media = useCameraDialogMedia({
    node,
    namespace,
    view,
    fps,
    nodeUID,
    fetchable,
    requestMjpeg: transport.requestMjpeg,
    liveGranted: transport.liveGranted,
    // Technical and 429 fallbacks use the still-frame endpoint, as does the guest's snapshot-only preview. 401/403
    // never reach it.
    wantsStills: foreground && fetchable && (stillsOnly || transport.whepNeedsStill),
    load: mediaClient?.request ?? request,
    cameraClock: transport.cameraClock,
  });

  const dismiss = useRef(onDismiss);
  dismiss.current = onDismiss;
  useEffect(() => {
    const element = dialog.current!;
    if (!element.open) element.showModal();
    const closed = () => dismiss.current();
    element.addEventListener("close", closed);
    return () => element.removeEventListener("close", closed);
  }, []);

  const identity = stillsOnly ? [namespace, node, nodeUID].filter(Boolean).join(" · ") : node;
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
      <PreviewFrame
        whepOn={transport.whepOn}
        whepPlaying={transport.whepPlaying}
        whepPhase={transport.whepPhase}
        whepVideo={whepVideo}
        cell={cell}
        view={view}
        frame={media.frame}
        zh={zh}
        onLoad={media.measurePaint}
      />
      <PreviewFooter cell={cell} media={media} zh={zh} />
      <div className="station-toast-host" aria-live="polite" />
    </dialog>
  );
}

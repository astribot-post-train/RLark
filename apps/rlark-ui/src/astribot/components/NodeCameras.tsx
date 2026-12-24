import { Camera } from "lucide-react";
import { bilingual } from "../i18n";
import { cameraAge, cameraCells, publishedCameras, type CameraCell, type CameraView } from "../lib/cameras";
import type { CameraSnapshot } from "../lib/cameraPreview";
import { isRobotNode } from "../lib/robotPower";
import { useNodeCameras } from "./useNodeCameras";
import "./NodeCameras.css";

type OpenCamera = (view: CameraView, trigger: HTMLElement) => void;

// A robot's cameras, 2 x 2 (head, torso / wrist_left, wrist_right), for a node with a robot model only.
export function NodeCameras({ node, namespace, labels, published, zh, heading, onOpen, active = true }: {
  node: string;
  namespace: string;
  labels?: Record<string, string>;
  published?: string;
  zh: boolean;
  heading?: string;
  onOpen?: OpenCamera;
  active?: boolean;
}) {
  const t = bilingual(zh);
  const robot = isRobotNode(labels);
  const { report, failure, frames, missed } = useNodeCameras(robot, node, namespace, active);
  if (!robot) return null;
  const cells = failure ? cameraCells(publishedCameras(published), zh, false) : cameraCells(report, zh);
  return (
    <section className="node-detail-section node-cameras">
      <span className="node-detail-label">
        <Camera size={14} />
        {heading ?? t("相机", "Cameras")}
      </span>
      <div className="node-cameras-grid">
        {cells.map((cell) => (
          <NodeCamera
            key={cell.view} cell={cell} frame={cell.frames ? frames[cell.view] : undefined} missed={missed[cell.view]}
            reported={report !== undefined} zh={zh} onOpen={onOpen}
          />
        ))}
      </div>
      {failure && (
        <small role="status" className="muted">
          {t("读不到相机状态：", "The cameras' state is not read: ")}
          {failure}
        </small>
      )}
    </section>
  );
}

function NodeCamera({ cell, frame, missed, reported, zh, onOpen }: {
  cell: CameraCell;
  frame?: CameraSnapshot;
  // Why the last read of its frame failed.
  missed?: string;
  reported: boolean;
  zh: boolean;
  onOpen?: OpenCamera;
}) {
  const t = bilingual(zh);
  // A camera the robot calls fine whose frame the console has not got says so, not the camera's state.
  const waiting = missed ? `${t("读不到画面：", "No frame: ")}${missed}` : t("等待画面", "Waiting for a frame");
  const media = frame
    ? <img src={frame.url} alt={cell.name} />
    : <div className="node-camera-blank">{cell.frames ? waiting : cell.badge}</div>;
  return (
    <figure className={`node-camera${cell.present === false ? " is-missing" : ""}`}>
      {onOpen ? (
        <button
          type="button" className="node-camera-open" aria-label={`${cell.name} · ${cell.badge}`} aria-haspopup="dialog"
          onClick={(event) => onOpen(cell.view, event.currentTarget)}
        >
          {media}
        </button>
      ) : media}
      <figcaption>
        <strong>{cell.name}</strong>
        {cell.present && <span className={`status status-${cell.tone}`}><i />{cell.badge}</span>}
        {frame && <small className="muted">{cameraAge((frame.age ?? 0) + (performance.now() - frame.receivedAt) / 1000, zh)}</small>}
        {!frame && cell.present && reported && <small className="muted">{cell.age}</small>}
      </figcaption>
      {cell.note && <small className="node-camera-note">{cell.note}</small>}
      {cell.advice && <small className="node-camera-note muted">{cell.advice}</small>}
    </figure>
  );
}

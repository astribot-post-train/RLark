import { Camera } from "lucide-react";
import { bilingual } from "../i18n";
import { cameraCells, publishedCameras, type CameraCell, type CameraReport, type CameraView } from "../lib/cameras";
import { isRobotNode } from "../lib/robotPower";
import { CameraVideo } from "./CameraVideo";
import { useNodeCameras } from "./useNodeCameras";
import "./NodeCameras.css";

type OpenCamera = (view: CameraView, trigger: HTMLElement) => void;

function cameraFpsText(camera?: CameraReport): string {
  if (!camera || camera.state === "stale" || camera.state === "absent") return "";
  if (typeof camera.fps !== "number" || !Number.isFinite(camera.fps)) return "";
  return `${camera.fps.toFixed(1)} fps`;
}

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
  const { report, failure } = useNodeCameras(robot, node, namespace, active);
  if (!robot) return null;
  const effectiveReport = failure ? publishedCameras(published) : report;
  const cells = failure ? cameraCells(effectiveReport, zh, false) : cameraCells(report, zh);
  return (
    <section className="node-detail-section node-cameras">
      <span className="node-detail-label">
        <Camera size={14} aria-hidden="true" />
        {heading ?? t("相机", "Cameras")}
      </span>
      <div className="node-cameras-grid">
        {cells.map((cell) => (
          <NodeCamera
            key={cell.view}
            cell={cell}
            fps={cameraFpsText(effectiveReport?.cameras[cell.view])}
            node={node}
            namespace={namespace}
            paused={!active}
            reported={report !== undefined}
            zh={zh}
            onOpen={onOpen}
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

function NodeCamera({ cell, fps, node, namespace, paused, reported, zh, onOpen }: {
  cell: CameraCell;
  fps: string;
  node: string;
  namespace: string;
  paused: boolean;
  reported: boolean;
  zh: boolean;
  onOpen?: OpenCamera;
}) {
  const media = cell.frames
    ? <CameraVideo node={node} namespace={namespace} view={cell.view} quality="hd" paused={paused} zh={zh} />
    : <span className="node-camera-blank">{cell.badge}</span>;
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
        {cell.present && fps && <span className="node-camera-fps">{fps}</span>}
        {cell.present && reported && <small className="muted">{cell.age}</small>}
      </figcaption>
      {cell.note && <small className="node-camera-note">{cell.note}</small>}
      {cell.advice && <small className="node-camera-note muted">{cell.advice}</small>}
    </figure>
  );
}

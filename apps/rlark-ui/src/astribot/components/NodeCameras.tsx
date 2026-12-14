import { useEffect, useRef, useState } from "react";
import { Camera } from "lucide-react";
import { request, requestJson } from "../../api.js";
import { bilingual } from "../i18n";
import {
  cameraAge,
  cameraCells,
  cameraFramePath,
  camerasPath,
  publishedCameras,
  type CamerasReport,
  type CameraView,
} from "../lib/cameras";
import { isRobotNode } from "../lib/robotPower";
import "./NodeCameras.css";

// Each view's last frame: its object URL, its age when it came (X-Age-Seconds) and when that was.
type Frames = Partial<Record<CameraView, { url: string; age: number; at: number }>>;

const pause = (ms: number) => new Promise((resolve) => window.setTimeout(resolve, ms));

async function waitUntilShown(signal: AbortSignal, activeRef: { current: boolean }, resumers: Set<() => void>) {
  while ((document.hidden || !activeRef.current) && !signal.aborted) {
    await new Promise<void>((resolve) => {
      document.addEventListener("visibilitychange", () => resolve(), { once: true, signal });
      signal.addEventListener("abort", () => resolve(), { once: true });
      resumers.add(resolve);
    });
  }
}

// Holds one connection for the report and one for frames (never an <img> stream, which stalls HTTP/1.1 tabs).
// While active is false the loops idle without tearing down the last frames.
function useNodeCameras(robot: boolean, node: string, namespace: string, active: boolean) {
  const [report, setReport] = useState<CamerasReport>();
  const [failure, setFailure] = useState("");
  const [frames, setFrames] = useState<Frames>({});
  const [missed, setMissed] = useState<Partial<Record<CameraView, string>>>({});
  const views = useRef<CameraView[]>([]);
  const activeRef = useRef(active);
  activeRef.current = active;
  const resumeRef = useRef(new Set<() => void>());

  useEffect(() => {
    if (active) resumeRef.current.forEach((resolve) => resolve());
    resumeRef.current.clear();
  }, [active]);

  useEffect(() => {
    if (!robot) return;
    const stop = new AbortController();
    const resumers = resumeRef.current;
    const within = (ms: number) => AbortSignal.any([stop.signal, AbortSignal.timeout(ms)]);
    const shown = () => waitUntilShown(stop.signal, activeRef, resumers);
    const shot: Frames = {};

    // Report loop: asked for, answered or timed out, 2 s, again.
    const pollReport = async () => {
      while (!stop.signal.aborted) {
        await shown();
        if (stop.signal.aborted) return;
        try {
          const next = await requestJson<CamerasReport>(camerasPath(node, namespace), { signal: within(5000) });
          if (stop.signal.aborted) return;
          views.current = cameraCells(next, true).filter((cell) => cell.frames).map((cell) => cell.view);
          setReport(next);
          setFailure("");
        } catch (error) {
          if (stop.signal.aborted) return;
          views.current = [];
          setReport(undefined);
          setFailure((error as Error).message);
        }
        await pause(2000);
      }
    };

    const fetchViewFrame = async (view: CameraView) => {
      try {
        const response = await request(cameraFramePath(node, namespace, view), { signal: within(3000) });
        const blob = await response.blob();
        if (stop.signal.aborted) return;
        if (shot[view]) URL.revokeObjectURL(shot[view].url);
        shot[view] = { url: URL.createObjectURL(blob), age: Number(response.headers.get("X-Age-Seconds")), at: performance.now() };
        setFrames({ ...shot });
        setMissed((prev) => ({ ...prev, [view]: undefined }));
      } catch (error) {
        if (!stop.signal.aborted) setMissed((prev) => ({ ...prev, [view]: (error as Error).message }));
      }
    };

    // Frame loop: one request at a time, each view in turn, at most 5/s each.
    const pollFrames = async () => {
      while (!stop.signal.aborted) {
        const started = performance.now();
        for (const view of views.current) {
          await shown();
          if (stop.signal.aborted) return;
          await fetchViewFrame(view);
        }
        await pause(Math.max(0, 200 - (performance.now() - started)));
      }
    };

    void pollReport();
    void pollFrames();

    return () => {
      stop.abort();
      resumers.forEach((resolve) => resolve());
      resumers.clear();
      Object.values(shot).forEach((frame) => URL.revokeObjectURL(frame.url));
      views.current = [];
      setReport(undefined);
      setFailure("");
      setFrames({});
      setMissed({});
    };
  }, [robot, node, namespace]);

  return { report, failure, frames, missed };
}

// A robot's cameras, 2 x 2 (head, torso / wrist_left, wrist_right), for a node with a robot model only.
export function NodeCameras({ node, namespace, labels, published, zh, heading, onOpen, active = true }: {
  node: string;
  namespace: string;
  labels?: Record<string, string>;
  published?: string;
  zh: boolean;
  heading?: string;
  onOpen?: (view: CameraView, trigger: HTMLElement) => void;
  active?: boolean;
}) {
  const t = bilingual(zh);
  const robot = isRobotNode(labels);
  const { report, failure, frames, missed } = useNodeCameras(robot, node, namespace, active);
  if (!robot) return null;
  const cells = failure ? cameraCells(publishedCameras(published), zh, false) : cameraCells(report, zh);
  const now = performance.now();
  return (
    <section className="node-detail-section node-cameras">
      <span className="node-detail-label">
        <Camera size={14} />
        {heading ?? t("相机", "Cameras")}
      </span>
      <div className="node-cameras-grid">
        {cells.map((cell) => {
          const frame = cell.frames ? frames[cell.view] : undefined;
          // A camera the robot calls fine whose frame the console has not got says so, not the camera's state.
          const blank = !cell.frames
            ? cell.badge
            : missed[cell.view]
              ? `${t("读不到画面：", "No frame: ")}${missed[cell.view]}`
              : t("等待画面", "Waiting for a frame");
          const media = frame ? <img src={frame.url} alt={cell.name} /> : <div className="node-camera-blank">{blank}</div>;
          return (
            <figure key={cell.view} className={`node-camera${cell.present === false ? " is-missing" : ""}`}>
              {onOpen ? (
                <button
                  type="button"
                  className="node-camera-open"
                  onClick={(event) => onOpen(cell.view, event.currentTarget)}
                  aria-label={`${cell.name} · ${cell.badge}`}
                  aria-haspopup="dialog"
                >
                  {media}
                </button>
              ) : media}
              <figcaption>
                <strong>{cell.name}</strong>
                {cell.present && <span className={`status status-${cell.tone}`}><i />{cell.badge}</span>}
                {frame ? (
                  <small className="muted">{cameraAge(frame.age + (now - frame.at) / 1000, zh)}</small>
                ) : (
                  cell.present && report && <small className="muted">{cell.age}</small>
                )}
              </figcaption>
              {cell.note && <small className="node-camera-note">{cell.note}</small>}
              {cell.advice && <small className="node-camera-note muted">{cell.advice}</small>}
            </figure>
          );
        })}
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

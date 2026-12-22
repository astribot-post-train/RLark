import { useEffect, useRef, useState } from "react";
import { request, requestJson } from "../../api.js";
import { cameraCells, cameraFramePath, camerasPath, type CamerasReport, type CameraView } from "../lib/cameras";

// A view's last frame: its object URL, its age when it came (X-Age-Seconds) and when that was.
export type CameraFrame = { url: string; age: number; at: number };
type Frames = Partial<Record<CameraView, CameraFrame>>;

// What the two loops share: when to end, and when to wait because nobody sees the cameras.
type Polling = { signal: AbortSignal; shown: () => Promise<void> };

const pause = (ms: number) => new Promise((resolve) => window.setTimeout(resolve, ms));
const within = (signal: AbortSignal, ms: number) => AbortSignal.any([signal, AbortSignal.timeout(ms)]);

async function waitUntilShown(signal: AbortSignal, activeRef: { current: boolean }, resumers: Set<() => void>) {
  while ((document.hidden || !activeRef.current) && !signal.aborted) {
    await new Promise<void>((resolve) => {
      document.addEventListener("visibilitychange", () => resolve(), { once: true, signal });
      signal.addEventListener("abort", () => resolve(), { once: true });
      resumers.add(resolve);
    });
  }
}

// Report loop: asked for, answered or timed out, 2 s, again.
async function pollReport({ signal, shown }: Polling, path: string, onReport: (report?: CamerasReport, failure?: string) => void) {
  while (!signal.aborted) {
    await shown();
    if (signal.aborted) return;
    try {
      const report = await requestJson<CamerasReport>(path, { signal: within(signal, 5000) });
      if (signal.aborted) return;
      onReport(report);
    } catch (error) {
      if (signal.aborted) return;
      onReport(undefined, (error as Error).message);
    }
    await pause(2000);
  }
}

// Frame loop: one request at a time, each view in turn, at most 5/s each.
async function pollFrames({ signal, shown }: Polling, views: { current: CameraView[] }, fetchFrame: (view: CameraView) => Promise<void>) {
  while (!signal.aborted) {
    const started = performance.now();
    for (const view of views.current) {
      await shown();
      if (signal.aborted) return;
      await fetchFrame(view);
    }
    await pause(Math.max(0, 200 - (performance.now() - started)));
  }
}

// Holds one connection for the report and one for frames (never an <img> stream, which stalls HTTP/1.1 tabs).
// While active is false the loops idle without tearing down the last frames.
export function useNodeCameras(robot: boolean, node: string, namespace: string, active: boolean) {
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
    const { signal } = stop;
    const resumers = resumeRef.current;
    const polling = { signal, shown: () => waitUntilShown(signal, activeRef, resumers) };
    const shot: Frames = {};

    const showReport = (next?: CamerasReport, reason = "") => {
      views.current = next ? cameraCells(next, true).filter((cell) => cell.frames).map((cell) => cell.view) : [];
      setReport(next);
      setFailure(reason);
    };
    const fetchFrame = async (view: CameraView) => {
      try {
        const response = await request(cameraFramePath(node, namespace, view), { signal: within(signal, 3000) });
        const blob = await response.blob();
        if (signal.aborted) return;
        if (shot[view]) URL.revokeObjectURL(shot[view].url);
        shot[view] = { url: URL.createObjectURL(blob), age: Number(response.headers.get("X-Age-Seconds")), at: performance.now() };
        setFrames({ ...shot });
        setMissed((prev) => ({ ...prev, [view]: undefined }));
      } catch (error) {
        if (!signal.aborted) setMissed((prev) => ({ ...prev, [view]: (error as Error).message }));
      }
    };
    void pollReport(polling, camerasPath(node, namespace), showReport);
    void pollFrames(polling, views, fetchFrame);

    return () => {
      stop.abort();
      resumers.forEach((resolve) => resolve());
      resumers.clear();
      Object.values(shot).forEach((frame) => URL.revokeObjectURL(frame.url));
      showReport();
      setFrames({});
      setMissed({});
    };
  }, [robot, node, namespace]);

  return { report, failure, frames, missed };
}

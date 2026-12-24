import { useEffect, useRef, useState } from "react";
import { request, requestJson } from "../../api.js";
import { fetchCameraSnapshot, type CameraSnapshot } from "../lib/cameraPreview";
import { cameraCells, cameraFramePath, camerasPath, type CamerasReport, type CameraView } from "../lib/cameras";
import { pollSnapshots } from "./useCameraSnapshots";
import { usePageForeground } from "./useCameraTransport";

type Frames = Partial<Record<CameraView, CameraSnapshot>>;

const REPORT_PAUSE_MS = 2000;
// At most five frames a second of each view.
const FRAME_ROUND_MS = 200;

const within = (signal: AbortSignal, ms: number) => AbortSignal.any([signal, AbortSignal.timeout(ms)]);

// Reads the cameras' report until stopped: asked for, answered or timed out, a pause, again.
function pollReport(path: string, onReport: (report?: CamerasReport, failure?: string) => void) {
  const closing = new AbortController();
  let timer = 0;
  const read = async () => {
    try {
      const report = await requestJson<CamerasReport>(path, { signal: within(closing.signal, 5000) });
      if (!closing.signal.aborted) onReport(report);
    } catch (error) {
      if (!closing.signal.aborted) onReport(undefined, (error as Error).message);
    }
    if (!closing.signal.aborted) timer = window.setTimeout(() => void read(), REPORT_PAUSE_MS);
  };
  void read();
  return () => {
    closing.abort();
    window.clearTimeout(timer);
  };
}

// The node's last frames, whose pictures live as long as the node is shown.
function useFrames() {
  const [frames, setFrames] = useState<Frames>({});
  const latest = useRef<Frames>({});
  const replace = (next: Frames) => {
    latest.current = next;
    setFrames(next);
  };
  const show = (view: CameraView, shot: CameraSnapshot) => {
    const previous = latest.current[view];
    if (previous) URL.revokeObjectURL(previous.url);
    replace({ ...latest.current, [view]: shot });
  };
  const clear = () => {
    Object.values(latest.current).forEach((shot) => URL.revokeObjectURL(shot.url));
    replace({});
  };
  return { frames, show, clear };
}

// A robot's camera report and frames, over one connection each (never an <img> stream, which stalls HTTP/1.1 tabs).
// While active is false or the tab is hidden nothing is asked for and the last frames stay.
export function useNodeCameras(robot: boolean, node: string, namespace: string, active: boolean) {
  const [report, setReport] = useState<CamerasReport>();
  const [failure, setFailure] = useState("");
  const { frames, show, clear } = useFrames();
  const [missed, setMissed] = useState<Partial<Record<CameraView, string>>>({});
  const shown = usePageForeground() && robot && active;
  // Joined, so that a new report of the same cameras does not start the frames anew.
  const viewKey = report ? cameraCells(report, true).filter((cell) => cell.frames).map((cell) => cell.view).join(",") : "";

  useEffect(() => () => {
    setReport(undefined);
    setFailure("");
    clear();
    setMissed({});
    // eslint-disable-next-line react-hooks/exhaustive-deps -- clear works on the same frames in every drawing
  }, [robot, node, namespace]);

  useEffect(() => {
    if (!shown) return;
    return pollReport(camerasPath(node, namespace), (next, reason = "") => {
      setReport(next);
      setFailure(reason);
    });
  }, [shown, node, namespace]);

  useEffect(() => {
    if (!shown || !viewKey) return;
    return pollSnapshots(
      viewKey.split(",") as CameraView[],
      0,
      (view, signal) => fetchCameraSnapshot(request, cameraFramePath(node, namespace, view), within(signal, 3000)),
      (view, shot) => {
        show(view, shot);
        setMissed((current) => ({ ...current, [view]: undefined }));
      },
      {
        nextDelayMs: (roundMs) => Math.max(0, FRAME_ROUND_MS - roundMs),
        onMissed: (view, reason) => setMissed((current) => ({ ...current, [view]: reason })),
      },
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps -- show works on the same frames in every drawing
  }, [shown, node, namespace, viewKey]);

  return { report, failure, frames, missed };
}

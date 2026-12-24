import { useCallback, useEffect, useState } from "react";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import { fetchCameraSnapshot, type CameraSnapshot } from "../lib/cameraPreview";
import { cameraFramePath, type CameraCell, type CameraMediaClient, type CameraView } from "../lib/cameras";

// Each camera's last picture ("<namespace>/<node>/<view>"), kept through what starts a preview anew
// (scrolled away and back, a live slot given or taken, the robot's cameras restarting).
const lastShots = new Map<string, CameraSnapshot>();

function shotKeyOf(namespace: string, node: string, view: CameraView) {
  return `${namespace}/${node}/${view}`;
}

// Asks for one frame per view, one at a time, until stopped or the tab is hidden: the page starts it anew. A round
// follows the last by nextDelayMs of the time that one took: every few seconds where the page asks for no other pace.
export function pollSnapshots(
  views: CameraView[],
  firstDelayMs: number,
  fetchShot: (view: CameraView, signal: AbortSignal) => Promise<CameraSnapshot | undefined>,
  onShot: (view: CameraView, shot: CameraSnapshot) => void,
  { nextDelayMs = () => cameraMediaScheduler.nextSnapshotDelayMs(), onMissed }: {
    nextDelayMs?: (roundMs: number) => number;
    onMissed?: (view: CameraView, reason: string) => void;
  } = {},
) {
  const closing = new AbortController();
  let timer = 0;
  const ask = async () => {
    const started = performance.now();
    for (const view of views) {
      if (document.hidden) return;
      // A failed fetch keeps the last picture until the next successful one.
      const shot = await fetchShot(view, closing.signal).catch((error: Error) => {
        if (!closing.signal.aborted) onMissed?.(view, error.message);
      });
      if (shot) onShot(view, shot);
      if (closing.signal.aborted) return;
    }
    if (!document.hidden) timer = window.setTimeout(() => void ask(), nextDelayMs(performance.now() - started));
  };
  timer = window.setTimeout(() => void ask(), firstDelayMs);
  return () => {
    closing.abort();
    window.clearTimeout(timer);
  };
}

// A card's still frames by view, and what keeps another as a view's last picture.
export function useCameraSnapshots({
  cells,
  node,
  namespace,
  nodeUID,
  previewActive,
  snapshotKey,
  load,
}: {
  cells: CameraCell[];
  node: string;
  namespace: string;
  nodeUID?: string;
  previewActive: boolean;
  // The views to ask for, joined with commas.
  snapshotKey: string;
  load: CameraMediaClient["request"];
}) {
  const [frames, setFrames] = useState<Partial<Record<CameraView, CameraSnapshot>>>(() =>
    Object.fromEntries(
      cells.flatMap((cell) => {
        const shot = lastShots.get(shotKeyOf(namespace, node, cell.view));
        return shot ? [[cell.view, shot]] : [];
      }),
    ),
  );

  const keepShot = useCallback(
    (view: CameraView, shot: CameraSnapshot) => {
      const key = shotKeyOf(namespace, node, view);
      const previous = lastShots.get(key);
      lastShots.set(key, shot);
      setFrames((current) => ({ ...current, [view]: shot }));
      if (previous) window.setTimeout(() => URL.revokeObjectURL(previous.url), 1000);
    },
    [namespace, node],
  );

  useEffect(() => {
    if (!previewActive || !snapshotKey) return;
    const views = snapshotKey.split(",") as CameraView[];
    // The first one at once where there is no picture yet; jitter keeps a wall of cards from asking together.
    const allCached = views.every((view) => lastShots.has(shotKeyOf(namespace, node, view)));
    return pollSnapshots(
      views,
      Math.random() * (allCached ? 1500 : 300),
      (view, signal) => fetchCameraSnapshot(load, cameraFramePath(node, namespace, view, nodeUID), signal),
      keepShot,
    );
  }, [previewActive, node, namespace, snapshotKey, nodeUID, load, keepShot]);

  return { frames, keepShot };
}

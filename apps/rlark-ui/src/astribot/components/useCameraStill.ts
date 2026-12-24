import { useEffect, useReducer } from "react";
import { request } from "../../api";
import { cameraFramePath, type CameraMediaClient, type CameraView } from "../lib/cameras";

// A still is a whole JPEG for each viewer over the office's uplink, so one stands in for a video only once a minute.
const STAND_IN_MS = 60_000;
// A robot operator's page has stills and no video.
const GUEST_MS = 5000;
const TIMEOUT_MS = 4000;

export type CameraStillPicture = { url: string; takenAt: number; askedAt: number };

export interface CameraStillSource {
  node: string;
  namespace: string;
  view: CameraView;
  // The robot operator's own client, and the node its requests are pinned to.
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
}

// Each camera's last picture by its path, kept while nothing shows it: a card scrolled back into view, or a video that
// ends again, waits for its next turn instead of fetching another.
const lastStills = new Map<string, CameraStillPicture>();

// The camera's newest JPEG while it is wanted, fetched again at its interval. A failed fetch keeps the last picture.
export function useCameraStill(
  { node, namespace, view, mediaClient, nodeUID }: CameraStillSource,
  wanted: boolean,
): CameraStillPicture | undefined {
  const [, redraw] = useReducer((count: number) => count + 1, 0);
  const path = cameraFramePath(node, namespace, view, nodeUID);
  const load = mediaClient?.request ?? request;
  const interval = mediaClient ? GUEST_MS : STAND_IN_MS;

  useEffect(() => {
    if (!wanted) return;
    const closing = new AbortController();
    let timer = 0;
    const ask = async () => {
      const askedAt = Date.now();
      try {
        const response = await load(path, {
          signal: AbortSignal.any([closing.signal, AbortSignal.timeout(TIMEOUT_MS)]),
        });
        const blob = await response.blob();
        if (closing.signal.aborted) return;
        const previous = lastStills.get(path);
        const takenAt = Date.now() - Number(response.headers.get("X-Age-Seconds")) * 1000;
        lastStills.set(path, { url: URL.createObjectURL(blob), takenAt, askedAt });
        if (previous) window.setTimeout(() => URL.revokeObjectURL(previous.url), 1000);
        redraw();
      } catch {
        // The last picture stays, with its time.
      }
      if (!closing.signal.aborted) timer = window.setTimeout(() => void ask(), interval);
    };
    // The jitter keeps a wall of cards from asking together.
    const due = (lastStills.get(path)?.askedAt ?? 0) + interval - Date.now();
    timer = window.setTimeout(() => void ask(), Math.max(due, 0) + Math.random() * 300);
    return () => {
      closing.abort();
      window.clearTimeout(timer);
    };
  }, [wanted, path, load, interval]);

  return wanted ? lastStills.get(path) : undefined;
}

import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import {
  cameraFramePath,
  cameraStreamPath,
  formatCameraMilliseconds,
  readCameraAge,
  type CameraCell,
  type CameraFps,
  type CameraMediaClient,
  type CameraView,
} from "../lib/cameras";
import { cameraFrames } from "../lib/cameraStream";

export type CameraSnapshot = {
  url: string;
  age?: number;
  fetchMs: number;
  receivedAt: number;
};

// Each camera's last picture ("<namespace>/<node>/<view>"), kept through what starts a preview anew
// (scrolled away and back, a live slot given or taken, the robot's cameras restarting).
const lastShots = new Map<string, CameraSnapshot>();

// The newest streamed frame: its capture time, the camera's reported age and the time the response arrived.
type LiveFrame = {
  capturedAtMs?: number;
  ageSeconds?: number;
  fetchMs?: number;
  receivedAt: number;
};

function shotKeyOf(namespace: string, node: string, view: CameraView) {
  return `${namespace}/${node}/${view}`;
}

function formatLiveMetrics(
  shot: LiveFrame,
  bigName: string | undefined,
  clockOffsetMs: number | undefined,
  zh: boolean,
) {
  const at = performance.now();
  const age =
    shot.ageSeconds !== undefined
      ? shot.ageSeconds * 1000
      : shot.capturedAtMs !== undefined && clockOffsetMs !== undefined
        ? Math.max(0, at + clockOffsetMs - shot.capturedAtMs)
        : undefined;
  // A frame kept for more than ten seconds is stale even if the service reported a smaller age for it.
  const stale = at - shot.receivedAt >= 10000 || (age !== undefined && age >= 5000);
  return [
    bigName ? `${bigName} · ${zh ? "帧龄" : "Frame age"} ${formatCameraMilliseconds(age)}` : "",
    `${zh ? "取图" : "Fetch"} ${formatCameraMilliseconds(shot.fetchMs)}`,
    stale && (zh ? "画面已过期" : "Stale frame"),
  ]
    .filter(Boolean)
    .join(" · ");
}

function writeMeasuredFps(
  target: HTMLSpanElement | null,
  rate: number | null,
  refusal: string,
  zh: boolean,
) {
  if (!target) return;
  target.textContent =
    rate === null
      ? zh
        ? "抽帧"
        : "Snapshots"
      : `${zh ? "实测" : "Measured"} ${rate.toFixed(1)} FPS`;
  if (rate !== null) {
    target.title = zh
      ? "约一秒内浏览器收到的不同画面"
      : "Different frames the browser received in about a second";
    return;
  }
  target.title = refusal
    ? zh
      ? `实时流没有开起来：${refusal}；先显示抽帧，会自动重试`
      : `The live stream did not start: ${refusal}; a snapshot stands in and it retries by itself`
    : zh
      ? "实时流还没有画面（正在连接，或被 Gateway 的路数上限、网络挡住），先显示抽帧，会自动重试"
      : "The live stream has no picture yet (connecting, or refused by the Gateway's stream limit or the network); a snapshot stands in and it retries by itself";
}

// Slow still preview: one frame per view every few seconds, paused while the tab is hidden
// and torn down (timers, in-flight requests, object URLs) when the card stops.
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
    const snapshotViews = snapshotKey.split(",") as CameraView[];
    let inFlight: AbortController | undefined;
    let timer = 0;
    let stopped = false;

    const schedule = () => {
      timer = window.setTimeout(() => void ask(), cameraMediaScheduler.nextSnapshotDelayMs());
    };
    const ask = async () => {
      if (inFlight || document.hidden) return;
      const batch = new AbortController();
      inFlight = batch;
      try {
        for (const view of snapshotViews) {
          if (batch.signal.aborted || document.hidden) return;
          const started = performance.now();
          try {
            const signal = AbortSignal.any([batch.signal, AbortSignal.timeout(4000)]);
            const response = await load(cameraFramePath(node, namespace, view, nodeUID), {
              signal,
            });
            const blob = await response.blob();
            if (batch.signal.aborted) return;
            const receivedAt = performance.now();
            keepShot(view, {
              url: URL.createObjectURL(blob),
              age: readCameraAge(response.headers.get("X-Age-Seconds")),
              fetchMs: receivedAt - started,
              receivedAt,
            });
          } catch {
            // Keep the last picture until the next successful fetch.
          }
        }
      } finally {
        inFlight = undefined;
        if (!stopped && !document.hidden) schedule();
      }
    };

    // The first one at once where there is no picture yet; jitter keeps a wall of cards from asking together.
    const allCached = snapshotViews.every((view) =>
      lastShots.has(shotKeyOf(namespace, node, view)),
    );
    timer = window.setTimeout(() => void ask(), Math.random() * (allCached ? 1500 : 300));
    return () => {
      stopped = true;
      inFlight?.abort();
      window.clearTimeout(timer);
    };
  }, [previewActive, node, namespace, snapshotKey, nodeUID, load, keepShot]);

  return { frames, keepShot };
}

// Main camera MJPEG stream. Frames paint straight onto the <img> and metrics/rate straight onto their
// DOM nodes, throttled by requestAnimationFrame and a 1s tick, so a 30 FPS preview never re-renders React.
export function useCameraMjpegStream({
  streaming,
  node,
  namespace,
  streamView,
  bigName,
  fps,
  zh,
  nodeUID,
  load,
  bigImage,
  metrics,
  measuredFps,
  cameraClock,
  keepShot,
}: {
  streaming: boolean;
  node: string;
  namespace: string;
  streamView?: CameraView;
  bigName?: string;
  fps: CameraFps;
  zh: boolean;
  nodeUID?: string;
  load: CameraMediaClient["request"];
  bigImage: RefObject<HTMLImageElement | null>;
  metrics: RefObject<HTMLSpanElement | null>;
  measuredFps: RefObject<HTMLSpanElement | null>;
  cameraClock: RefObject<{ offsetMs: number } | undefined>;
  keepShot: (view: CameraView, shot: CameraSnapshot) => void;
}) {
  const live = useRef<LiveFrame | undefined>(undefined);
  const [hasLiveFrame, setHasLiveFrame] = useState(false);

  useEffect(() => {
    const paint = () => {
      const target = metrics.current;
      if (!target) return;
      const shot = live.current;
      target.textContent = shot
        ? formatLiveMetrics(shot, bigName, cameraClock.current?.offsetMs, zh)
        : "";
    };
    let distinct = 0;
    let measuredAt = 0;
    let refusal = "";
    const resetRate = () => {
      distinct = 0;
      measuredAt = 0;
      writeMeasuredFps(measuredFps.current, null, refusal, zh);
    };
    const clear = () => {
      live.current = undefined;
      resetRate();
      if (metrics.current) metrics.current.textContent = "";
    };

    setHasLiveFrame(false);
    if (!streaming || !streamView) {
      clear();
      return;
    }

    const image = bigImage.current;
    let connection: AbortController | undefined;
    let still: AbortController | undefined;
    let retry = 0;
    let url = "";
    let previousUrl = "";
    let hasFrame = false;
    let painting = 0;

    // Keep the last URL alive while the browser decodes the replacement.
    const showImage = (next: string) => {
      if (image) image.src = next;
      if (previousUrl) URL.revokeObjectURL(previousUrl);
      previousUrl = url;
      url = next;
    };
    const schedulePaint = () => {
      if (painting) return;
      painting = window.requestAnimationFrame(() => {
        painting = 0;
        paint();
      });
    };

    const fetchStill = async () => {
      if (document.hidden || still || connection) return;
      const controller = new AbortController();
      still = controller;
      const started = performance.now();
      try {
        const signal = AbortSignal.any([controller.signal, AbortSignal.timeout(4000)]);
        const response = await load(cameraFramePath(node, namespace, streamView, nodeUID), {
          signal,
        });
        const blob = await response.blob();
        if (controller.signal.aborted) return;
        const receivedAt = performance.now();
        showImage(URL.createObjectURL(blob));
        live.current = {
          ageSeconds: readCameraAge(response.headers.get("X-Age-Seconds")),
          fetchMs: receivedAt - started,
          receivedAt,
        };
        setHasLiveFrame(true);
        paint();
      } catch {
        // The stream keeps retrying; a still frame is only the fallback when it cannot.
      } finally {
        if (still === controller) still = undefined;
      }
    };

    const connect = async () => {
      if (document.hidden || connection) return;
      const controller = new AbortController();
      connection = controller;
      let firstFrameFetch: number | undefined;
      const started = performance.now();
      refusal = "";
      try {
        const streamPath = cameraStreamPath(node, namespace, streamView, fps, nodeUID);
        for await (const { jpeg, capturedAtMs, ageSeconds } of cameraFrames(
          streamPath,
          controller.signal,
        )) {
          if (connection !== controller || controller.signal.aborted) break;
          const receivedAt = performance.now();
          if (measuredAt) distinct++;
          else measuredAt = receivedAt;
          showImage(URL.createObjectURL(new Blob([jpeg], { type: "image/jpeg" })));
          firstFrameFetch ??= receivedAt - started;
          live.current = { capturedAtMs, ageSeconds, fetchMs: firstFrameFetch, receivedAt };
          if (!hasFrame) {
            hasFrame = true;
            setHasLiveFrame(true);
          }
          schedulePaint();
        }
      } catch (error) {
        refusal = (error as Error).message;
      } finally {
        controller.abort();
        if (connection === controller) {
          connection = undefined;
          resetRate();
          schedulePaint();
          if (!document.hidden) {
            if (!hasFrame) void fetchStill();
            retry = window.setTimeout(() => void connect(), hasFrame ? 1500 : 5000);
          }
        }
      }
    };

    const disconnect = () => {
      window.clearTimeout(retry);
      const active = connection;
      connection = undefined;
      active?.abort();
      const pendingStill = still;
      still = undefined;
      pendingStill?.abort();
      resetRate();
    };
    const visibility = () => {
      if (document.hidden) {
        disconnect();
        live.current = undefined;
        paint();
      } else {
        void connect();
      }
    };

    document.addEventListener("visibilitychange", visibility);
    const tick = window.setInterval(() => {
      if (document.hidden) return;
      paint();
      if (!measuredAt) return;
      const now = performance.now();
      writeMeasuredFps(measuredFps.current, (distinct * 1000) / (now - measuredAt), refusal, zh);
      distinct = 0;
      measuredAt = now;
    }, 1000);
    writeMeasuredFps(measuredFps.current, null, refusal, zh);
    // Give the revoked stream's abort time to reach the HTTP peer before handoff.
    retry = window.setTimeout(() => void connect(), 100);

    return () => {
      document.removeEventListener("visibilitychange", visibility);
      disconnect();
      window.clearInterval(tick);
      window.cancelAnimationFrame(painting);
      if (url) {
        keepShot(streamView, {
          url,
          age: live.current?.ageSeconds,
          fetchMs: live.current?.fetchMs ?? 0,
          receivedAt: live.current?.receivedAt ?? performance.now(),
        });
      }
      if (previousUrl) URL.revokeObjectURL(previousUrl);
      if (image) image.removeAttribute("src");
      clear();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [streaming, node, namespace, streamView, fps, zh, nodeUID, load, keepShot]);

  return hasLiveFrame;
}

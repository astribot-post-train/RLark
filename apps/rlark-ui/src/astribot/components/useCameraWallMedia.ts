import { useCallback, useEffect, useState, type RefObject } from "react";
import { bilingual } from "../i18n";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import { fetchCameraSnapshot, openCameraPreview, type CameraSnapshot, type FrameTimes } from "../lib/cameraPreview";
import {
  cameraFramePath,
  cameraStreamPath,
  formatCameraMilliseconds,
  type CameraCell,
  type CameraFps,
  type CameraMediaClient,
  type CameraView,
} from "../lib/cameras";

// Each camera's last picture ("<namespace>/<node>/<view>"), kept through what starts a preview anew
// (scrolled away and back, a live slot given or taken, the robot's cameras restarting).
const lastShots = new Map<string, CameraSnapshot>();

function shotKeyOf(namespace: string, node: string, view: CameraView) {
  return `${namespace}/${node}/${view}`;
}

// How old a streamed frame is, in milliseconds: as the camera reports it, else from the robot's clock.
function frameAge({ ageSeconds, capturedAtMs }: FrameTimes, at: number, clockOffsetMs: number | undefined) {
  if (ageSeconds !== undefined) return ageSeconds * 1000;
  if (capturedAtMs === undefined || clockOffsetMs === undefined) return undefined;
  return Math.max(0, at + clockOffsetMs - capturedAtMs);
}

function formatLiveMetrics(
  shot: FrameTimes,
  bigName: string | undefined,
  clockOffsetMs: number | undefined,
  zh: boolean,
) {
  const t = bilingual(zh);
  const at = performance.now();
  const age = frameAge(shot, at, clockOffsetMs);
  // A frame kept for more than ten seconds is stale even if the service reported a smaller age for it.
  const stale = at - shot.receivedAt >= 10000 || (age !== undefined && age >= 5000);
  return [
    bigName ? `${bigName} · ${t("帧龄", "Frame age")} ${formatCameraMilliseconds(age)}` : "",
    `${t("取图", "Fetch")} ${formatCameraMilliseconds(shot.fetchMs)}`,
    stale && t("画面已过期", "Stale frame"),
  ]
    .filter(Boolean)
    .join(" · ");
}

// What a card shows of its stream's rate, with the reason or the meaning on hover.
export type RateLabel = { text: string; title: string };

function writeRateLabel(target: HTMLSpanElement | null, { text, title }: RateLabel) {
  // The camera wall's tiles have no place for it.
  if (!target) return;
  target.textContent = text;
  target.title = title;
}

function measuredLabel(rate: number, zh: boolean): RateLabel {
  const t = bilingual(zh);
  return {
    text: `${t("实测", "Measured")} ${rate.toFixed(1)} FPS`,
    title: t("约一秒内浏览器收到的不同画面", "Different frames the browser received in about a second"),
  };
}

// What stands in the rate's place while the stream gives no frames.
function noFramesLabel(refusal: string, zh: boolean): RateLabel {
  const t = bilingual(zh);
  return {
    text: t("抽帧", "Snapshots"),
    title: refusal
      ? t(
          `实时流没有开起来：${refusal}；先显示抽帧，会自动重试`,
          `The live stream did not start: ${refusal}; a snapshot stands in and it retries by itself`,
        )
      : t(
          "实时流还没有画面（正在连接，或被 Gateway 的路数上限、网络挡住），先显示抽帧，会自动重试",
          "The live stream has no picture yet (connecting, or refused by the Gateway's stream limit or the network); a snapshot stands in and it retries by itself",
        ),
  };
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
          const framePath = cameraFramePath(node, namespace, view, nodeUID);
          // A failed fetch keeps the last picture until the next successful one.
          const shot = await fetchCameraSnapshot(load, framePath, batch.signal).catch(() => undefined);
          if (shot) keepShot(view, shot);
        }
      } finally {
        inFlight = undefined;
        if (!stopped && !document.hidden) schedule();
      }
    };

    // The first one at once where there is no picture yet; jitter keeps a wall of cards from asking together.
    const allCached = snapshotViews.every((view) => lastShots.has(shotKeyOf(namespace, node, view)));
    timer = window.setTimeout(() => void ask(), Math.random() * (allCached ? 1500 : 300));
    return () => {
      stopped = true;
      inFlight?.abort();
      window.clearTimeout(timer);
    };
  }, [previewActive, node, namespace, snapshotKey, nodeUID, load, keepShot]);

  return { frames, keepShot };
}

// The object URLs of the frames shown on an <img>. The last but one lives on while the browser decodes its replacement.
function frameURLs(image: HTMLImageElement | null) {
  let url = "";
  let previousUrl = "";
  return {
    show(next: string) {
      if (image) image.src = next;
      if (previousUrl) URL.revokeObjectURL(previousUrl);
      previousUrl = url;
      url = next;
    },
    // Clears the image and hands over its last URL, "" when it showed none.
    release() {
      if (previousUrl) URL.revokeObjectURL(previousUrl);
      image?.removeAttribute("src");
      return url;
    },
  };
}

// The rate of the distinct frames since it was last taken; null while no frame has come.
function frameRate() {
  let frames = 0;
  let since = 0;
  return {
    count(at: number) {
      if (since) frames++;
      else since = at;
    },
    take() {
      if (!since) return null;
      const now = performance.now();
      const rate = (frames * 1000) / (now - since);
      frames = 0;
      since = now;
      return rate;
    },
    reset() {
      frames = 0;
      since = 0;
    },
  };
}

type CameraStream = {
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
  // The rate's place while the card does not stream.
  stillsLabel: RateLabel;
  cameraClock: RefObject<{ offsetMs: number } | undefined>;
  keepShot: (view: CameraView, shot: CameraSnapshot) => void;
};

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
  stillsLabel: { text: stillsText, title: stillsTitle },
  cameraClock,
  keepShot,
}: CameraStream) {
  const [hasLiveFrame, setHasLiveFrame] = useState(false);

  useEffect(() => {
    setHasLiveFrame(false);
    if (metrics.current) metrics.current.textContent = "";
    if (!streaming || !streamView) return;
    writeRateLabel(measuredFps.current, noFramesLabel("", zh));

    const urls = frameURLs(bigImage.current);
    const rate = frameRate();
    let live: FrameTimes | undefined;
    let painting = 0;
    const paint = () => {
      if (!metrics.current) return;
      metrics.current.textContent = live ? formatLiveMetrics(live, bigName, cameraClock.current?.offsetMs, zh) : "";
    };
    const schedulePaint = () => {
      painting ||= window.requestAnimationFrame(() => {
        painting = 0;
        paint();
      });
    };
    const show = (url: string, times: FrameTimes) => {
      urls.show(url);
      live = times;
      setHasLiveFrame(true);
      schedulePaint();
    };

    const close = openCameraPreview({
      streamPath: cameraStreamPath(node, namespace, streamView, fps, nodeUID),
      framePath: cameraFramePath(node, namespace, streamView, nodeUID),
      load,
      onStill: show,
      onFrame: (url, times) => {
        rate.count(times.receivedAt);
        show(url, times);
      },
      onDisconnected: (refusal) => {
        rate.reset();
        writeRateLabel(measuredFps.current, noFramesLabel(refusal, zh));
        schedulePaint();
      },
      onHidden: () => {
        live = undefined;
        paint();
      },
    });
    const tick = window.setInterval(() => {
      if (document.hidden) return;
      paint();
      const measured = rate.take();
      if (measured !== null) writeRateLabel(measuredFps.current, measuredLabel(measured, zh));
    }, 1000);

    return () => {
      close();
      window.clearInterval(tick);
      window.cancelAnimationFrame(painting);
      const url = urls.release();
      if (url) {
        keepShot(streamView, {
          url,
          age: live?.ageSeconds,
          fetchMs: live?.fetchMs ?? 0,
          receivedAt: live?.receivedAt ?? performance.now(),
        });
      }
    };
    // bigName follows streamView and zh, and the refs keep their identity.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [streaming, node, namespace, streamView, fps, zh, nodeUID, load, keepShot]);

  useEffect(() => {
    if (!streaming) writeRateLabel(measuredFps.current, { text: stillsText, title: stillsTitle });
  }, [streaming, stillsText, stillsTitle, measuredFps]);

  return hasLiveFrame;
}

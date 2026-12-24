import { useEffect, useState, type RefObject } from "react";
import { bilingual } from "../i18n";
import { openCameraPreview, type CameraSnapshot, type FrameTimes } from "../lib/cameraPreview";
import { cameraFramePath, cameraStreamPath, type CameraFps, type CameraMediaClient } from "../lib/cameraRequests";
import type { CameraView } from "../lib/cameras";
import { formatMilliseconds } from "../lib/format";
import { frameRate, frameURLs } from "../lib/liveFrames";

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
    bigName ? `${bigName} · ${t("帧龄", "Frame age")} ${formatMilliseconds(age)}` : "",
    `${t("取图", "Fetch")} ${formatMilliseconds(shot.fetchMs)}`,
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

// Writes the streamed frame's name, age and fetch time onto their element, at most once per animation frame.
function liveCaption(target: RefObject<HTMLSpanElement | null>, describe: (shot: FrameTimes) => string) {
  let shown: FrameTimes | undefined;
  let painting = 0;
  const paint = () => {
    if (target.current) target.current.textContent = shown ? describe(shown) : "";
  };
  const schedulePaint = () => {
    painting ||= window.requestAnimationFrame(() => {
      painting = 0;
      paint();
    });
  };
  return {
    paint,
    schedulePaint,
    show(times: FrameTimes) {
      shown = times;
      schedulePaint();
    },
    clear() {
      shown = undefined;
      paint();
    },
    // Stops writing and hands over the times of the frame shown last.
    stop() {
      window.cancelAnimationFrame(painting);
      return shown;
    },
  };
}

// The frame shown last, as a still. A hidden tab has let go of its times.
const lastShot = (url: string, last?: FrameTimes): CameraSnapshot => ({
  url,
  age: last?.ageSeconds,
  fetchMs: last?.fetchMs ?? 0,
  receivedAt: last?.receivedAt ?? performance.now(),
});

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

// Paints one view's stream until the returned function ends it, which keeps the last frame as the view's still. Frames
// go straight onto the <img> and metrics/rate straight onto their DOM nodes, throttled by requestAnimationFrame and a
// 1s tick, so a 30 FPS preview never re-renders React.
function playStream(
  { node, namespace, bigName, fps, zh, nodeUID, load, bigImage, metrics, measuredFps, cameraClock, keepShot }: CameraStream,
  streamView: CameraView,
  onLive: () => void,
) {
  writeRateLabel(measuredFps.current, noFramesLabel("", zh));
  const urls = frameURLs(bigImage.current);
  const rate = frameRate();
  const caption = liveCaption(metrics, (shot) => formatLiveMetrics(shot, bigName, cameraClock.current?.offsetMs, zh));
  const show = (url: string, times: FrameTimes) => {
    urls.show(url);
    caption.show(times);
    onLive();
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
      caption.schedulePaint();
    },
    onHidden: caption.clear,
  });
  const tick = window.setInterval(() => {
    if (document.hidden) return;
    caption.paint();
    const measured = rate.take();
    if (measured !== null) writeRateLabel(measuredFps.current, measuredLabel(measured, zh));
  }, 1000);
  return () => {
    close();
    window.clearInterval(tick);
    const last = caption.stop();
    const url = urls.release();
    if (url) keepShot(streamView, lastShot(url, last));
  };
}

// Plays the main camera while its card streams; tells whether a frame of it is shown.
export function useCameraMjpegStream(stream: CameraStream) {
  const { streaming, node, namespace, streamView, fps, zh, nodeUID, load, metrics, measuredFps, keepShot } = stream;
  const { text: stillsText, title: stillsTitle } = stream.stillsLabel;
  const [hasLiveFrame, setHasLiveFrame] = useState(false);

  useEffect(() => {
    setHasLiveFrame(false);
    if (metrics.current) metrics.current.textContent = "";
    if (!streaming || !streamView) return;
    return playStream(stream, streamView, () => setHasLiveFrame(true));
    // bigName follows streamView and zh, and the refs keep their identity.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [streaming, node, namespace, streamView, fps, zh, nodeUID, load, keepShot]);

  useEffect(() => {
    if (!streaming) writeRateLabel(measuredFps.current, { text: stillsText, title: stillsTitle });
  }, [streaming, stillsText, stillsTitle, measuredFps]);

  return hasLiveFrame;
}

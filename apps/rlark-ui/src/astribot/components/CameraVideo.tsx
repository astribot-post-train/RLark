import { useEffect, useRef, type RefObject } from "react";
import { bilingual } from "../i18n";
import type { CameraView } from "../lib/cameras";
import { CameraStill } from "./CameraStill";
import { useCameraStill } from "./useCameraStill";
import { useCameraVideo, videoEndReason, type CameraVideoSource } from "./useCameraVideo";
import "./CameraVideo.css";

function shownFrames(video: HTMLVideoElement) {
  const { totalVideoFrames, droppedVideoFrames } = video.getVideoPlaybackQuality();
  return totalVideoFrames - droppedVideoFrames;
}

// Writes the frames shown in the last second straight to the label, without a render.
function useMeasuredRate(
  video: RefObject<HTMLVideoElement | null>,
  rate: RefObject<HTMLElement | null> | undefined,
  playing: boolean,
  zh: boolean,
) {
  useEffect(() => {
    const label = rate?.current;
    if (!label || !playing) return;
    const element = video.current!;
    let before = shownFrames(element);
    const tick = window.setInterval(() => {
      const frames = shownFrames(element);
      label.textContent = `${bilingual(zh)("实测", "Measured")} ${frames - before} FPS`;
      before = frames;
    }, 1000);
    return () => {
      window.clearInterval(tick);
      label.textContent = "";
    };
  }, [video, rate, playing, zh]);
}

// One camera's live video, filling its parent. When it ends, why, and a still picture until it plays again.
export function CameraVideo({
  rate,
  trouble = "",
  zh,
  ...source
}: CameraVideoSource & {
  view: CameraView;
  // Where the measured frame rate is written.
  rate?: RefObject<HTMLElement | null>;
  // What the robot itself says is wrong with the camera.
  trouble?: string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const video = useRef<HTMLVideoElement>(null);
  const state = useCameraVideo(video, source);
  const still = useCameraStill(source, state.phase === "ended");
  useMeasuredRate(video, rate, state.phase === "playing", zh);
  const reason = [trouble, videoEndReason(state, zh)].filter(Boolean).join(" · ");
  return (
    <span className="camera-video" data-phase={state.phase}>
      <video ref={video} muted playsInline />
      {state.phase === "connecting" && <span className="camera-video-text">{t("正在连接", "Connecting")}</span>}
      {state.phase === "waiting" && <span className="camera-video-text">{t("等待画面", "Waiting for a picture")}</span>}
      {state.phase === "ended" && (
        <CameraStill still={still} reason={reason} zh={zh}>
          <span className="camera-video-text">{reason}</span>
        </CameraStill>
      )}
    </span>
  );
}

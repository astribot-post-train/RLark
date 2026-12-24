import { useEffect, useState, type RefObject } from "react";
import { bilingual } from "../i18n";
import { playCamera } from "../lib/cameraPlayer";
import { cameraVideoPath, type CameraQuality, type VideoView } from "../lib/cameraRequests";
import { useWatched } from "./useWatched";

// The viewer is signed out, or may not see this robot: asking again does not help.
const REFUSED = [4401, 4403];
const FIRST_RETRY_MS = 2000;
const LAST_RETRY_MS = 60_000;

export type CameraVideoState =
  | { phase: "paused" | "connecting" | "playing" | "waiting" }
  | { phase: "ended"; code: number; reason: string };

export interface CameraVideoSource {
  node: string;
  namespace: string;
  view: VideoView;
  quality: CameraQuality;
  paused?: boolean;
}

// Why there is no video, "" while it has not ended.
export function videoEndReason(state: CameraVideoState, zh: boolean): string {
  const t = bilingual(zh);
  if (state.phase !== "ended") return "";
  if (state.reason) return state.reason;
  if (state.code === 4401) return t("登录已失效", "Signed out");
  if (state.code === 4403) return t("无权查看", "Not authorized");
  return t("视频连接中断，正在重试", "Video connection lost, retrying");
}

// Plays the camera in the element while it is on screen, in the foreground tab and not paused, and opens it again
// after it ended. "ended" stands until the next picture, so a retry does not hide why there is none.
export function useCameraVideo(
  video: RefObject<HTMLVideoElement | null>,
  { node, namespace, view, quality, paused = false }: CameraVideoSource,
): CameraVideoState {
  const active = useWatched(video) && !paused;
  const path = cameraVideoPath(node, namespace, view, quality);
  const [state, setState] = useState<CameraVideoState>({ phase: "connecting" });

  useEffect(() => {
    if (!active) return;
    setState({ phase: "connecting" });
    let retry = 0;
    let delay = FIRST_RETRY_MS;
    let stop = () => {};
    const play = () => {
      stop = playCamera(video.current!, path, {
        onPlaying: () => {
          delay = FIRST_RETRY_MS;
          setState({ phase: "playing" });
        },
        onWaiting: () => setState((current) => (current.phase === "ended" ? current : { phase: "waiting" })),
        onEnd: (code, reason) => {
          setState({ phase: "ended", code, reason });
          if (REFUSED.includes(code)) return;
          retry = window.setTimeout(play, delay);
          delay = Math.min(delay * 2, LAST_RETRY_MS);
        },
      });
    };
    play();
    return () => {
      window.clearTimeout(retry);
      stop();
    };
  }, [active, path, video]);

  return active ? state : { phase: "paused" };
}

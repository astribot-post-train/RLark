import { useEffect, useRef, useState, type RefObject } from "react";
import { request } from "../../api";
import { bilingual } from "../i18n";
import type { CameraFps, CameraMediaClient } from "../lib/cameraRequests";
import type { CameraCell } from "../lib/cameras";
import { useCameraMjpegStream, type RateLabel } from "./useCameraMjpegStream";
import { useCameraSnapshots } from "./useCameraSnapshots";
import { useCameraTransport } from "./useCameraTransport";
import { usePageForeground } from "./usePageForeground";

function useOnScreen(element: RefObject<HTMLElement | null>) {
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    const observer = new IntersectionObserver(
      (entries) => setVisible(entries.some((entry) => entry.isIntersecting)),
      { rootMargin: "0px" },
    );
    observer.observe(element.current!);
    return () => observer.disconnect();
  }, [element]);
  return visible;
}

// What a card that does not stream says, and why, where a streaming one shows its rate.
function stillsLabel(snapshots: boolean, liveEnabled: boolean, zh: boolean): RateLabel {
  const t = bilingual(zh);
  if (!snapshots) return { text: "", title: "" };
  return {
    text: t("抽帧", "Snapshots"),
    title: liveEnabled
      ? t(
          "实时流已到页面设置的最大路数，每几秒一帧；点画面右下角可让它开流",
          "The page's live-stream maximum is in use: a frame every few seconds; click the picture's lower right corner to stream it",
        )
      : t(
          "页面选了省流抽帧，每几秒一帧",
          "The page is set to snapshots: a frame every few seconds",
        ),
  };
}

// Says that the picture is still frames: with a button that streams the card ("pin") while it waits for an MJPEG slot,
// as plain words ("note") where a click would not help.
function snapshotsBadge({
  previewActive,
  liveEnabled,
  mediaActive,
  transport: { requestMjpeg, liveGranted, whepWaiting },
}: {
  previewActive: boolean;
  liveEnabled: boolean;
  mediaActive: boolean;
  transport: ReturnType<typeof useCameraTransport>;
}): "pin" | "note" | undefined {
  if (!previewActive) return undefined;
  if (requestMjpeg && !liveGranted) return "pin";
  const stillsOnly = liveEnabled ? whepWaiting : mediaActive;
  return stillsOnly ? "note" : undefined;
}

export type CardMediaOptions = {
  cells: CameraCell[];
  node: string;
  namespace: string;
  zh: boolean;
  online: boolean;
  expanded?: boolean;
  liveEnabled?: boolean;
  monitor?: boolean;
  fps: CameraFps;
  allowWhep?: boolean;
  // Guest operator page client; nodeUID pins those requests to the listed node.
  mediaClient?: CameraMediaClient;
  nodeUID?: string;
  // False keeps the tile from fetching any picture.
  mediaActive?: boolean;
};

// Runs a card's pictures: the main camera's stream or still frames, the strip's still frames, and the rate label.
export function useCardMedia({
  cells,
  node,
  namespace,
  zh,
  online,
  expanded = false,
  fps,
  liveEnabled = true,
  monitor = false,
  allowWhep = true,
  mediaClient,
  nodeUID,
  mediaActive = true,
}: CardMediaOptions) {
  const load = mediaClient?.request ?? request;
  const wall = useRef<HTMLDivElement>(null);
  const bigImage = useRef<HTMLImageElement>(null);
  const metrics = useRef<HTMLSpanElement>(null);
  const measuredFps = useRef<HTMLSpanElement>(null);
  const whepVideo = useRef<HTMLVideoElement>(null);
  const visible = useOnScreen(wall);
  const foreground = usePageForeground();
  const [big, ...small] = cells;
  // Only a camera that has sent a frame can be streamed; detail and zoom dialogs take over.
  const streamView = big?.frames && big.present !== false ? big.view : undefined;
  const leaseID = `${monitor ? "wall" : "card"}:${namespace}/${node}`;
  const previewActive = visible && foreground && !expanded && online;
  const wantsLive = mediaActive && previewActive && liveEnabled && streamView !== undefined;
  const transport = useCameraTransport(whepVideo, {
    leaseID, priority: "card", node, namespace, view: streamView, fps, nodeUID, mediaClient, allowWhep,
    whepWanted: wantsLive,
    mjpegWanted: wantsLive,
    showing: previewActive && streamView !== undefined,
  });

  const { whepOn, whepPlaying, streaming, cameraClock } = transport;
  const mainNeedsStill = whepOn ? transport.whepNeedsStill : !streaming;
  const stripViews = monitor ? [] : small.filter((cell) => cell.frames).map((cell) => cell.view);
  const snapshotViews = [mainNeedsStill && streamView, ...stripViews].filter(Boolean);
  const { frames, keepShot } = useCameraSnapshots({
    cells, node, namespace, nodeUID, previewActive, load,
    snapshotKey: mediaActive ? snapshotViews.join(",") : "",
  });
  const snapshots = mediaActive && online && streamView !== undefined && !whepPlaying;
  const hasLiveFrame = useCameraMjpegStream({
    streaming, node, namespace, streamView, bigName: big?.name, fps, zh, nodeUID, load,
    bigImage, metrics, measuredFps, cameraClock, keepShot,
    stillsLabel: stillsLabel(snapshots, liveEnabled, zh),
  });

  return {
    big, small, leaseID, wall, bigImage, metrics, measuredFps, whepVideo, transport, frames,
    mjpegPlaying: streaming && hasLiveFrame,
    snapshotsBadge: snapshotsBadge({ previewActive, liveEnabled, mediaActive, transport }),
  };
}

import { useEffect, useState, type RefObject } from "react";
import { cameraMediaScheduler } from "../lib/cameraMediaScheduler";
import { camerasPath, type CameraFps, type CameraMediaClient, type CameraView } from "../lib/cameras";
import { cameraTransportPlan, stationWhepEnabled, whepRetryBlocked } from "../lib/cameraWhepPlan";
import { useCameraClock } from "./useCameraClock";
import { useStationWhep } from "./useStationWhep";

export function usePageForeground() {
  const [foreground, setForeground] = useState(!document.hidden);
  useEffect(() => {
    const visibility = () => setForeground(!document.hidden);
    document.addEventListener("visibilitychange", visibility);
    return () => document.removeEventListener("visibilitychange", visibility);
  }, []);
  return foreground;
}

// How one camera reaches the page: WHEP where the build enables it, else MJPEG once the scheduler grants a slot, with
// still frames while neither plays. With WHEP on, MJPEG starts only after a technical failure.
export function useCameraTransport(
  whepVideo: RefObject<HTMLVideoElement | null>,
  {
    leaseID,
    priority,
    node,
    namespace,
    view,
    fps,
    nodeUID,
    mediaClient,
    allowWhep,
    whepWanted,
    mjpegWanted,
    showing,
  }: {
    leaseID: string;
    priority: "dialog" | "card";
    node: string;
    namespace: string;
    view: CameraView | undefined;
    fps: CameraFps;
    nodeUID?: string;
    mediaClient?: CameraMediaClient;
    allowWhep: boolean;
    // Whether the view may take a stream now, over either transport.
    whepWanted: boolean;
    mjpegWanted: boolean;
    // Whether the view shows a picture at all: one that waits for its WHEP slot shows still frames.
    showing: boolean;
  },
) {
  const whepOn = allowWhep && stationWhepEnabled(node);
  const [liveGranted, setLiveGranted] = useState(false);
  const { granted: whepGranted, phase: whepPhase } = useStationWhep(whepVideo, {
    leaseID,
    priority,
    node,
    namespace,
    view,
    fps,
    nodeUID,
    enabled: whepOn && whepWanted,
  });

  const whepQueued =
    whepOn && showing && !whepGranted && whepPhase !== "mjpeg" && !whepRetryBlocked(whepPhase);
  const plan = cameraTransportPlan({
    whepEnabled: whepOn,
    phase: whepQueued ? "rate-limited" : whepPhase,
    mjpegGranted: liveGranted,
  });
  const requestMjpeg = mjpegWanted && (!whepOn || plan.requestMjpeg);
  const streaming = requestMjpeg && liveGranted;

  useEffect(() => {
    if (!requestMjpeg) return;
    return cameraMediaScheduler.acquire(leaseID, priority, setLiveGranted);
  }, [leaseID, priority, requestMjpeg]);

  const cameraClock = useCameraClock(node, namespace, streaming, {
    requestJson: mediaClient?.requestJson,
    path: camerasPath(node, namespace, nodeUID),
    cacheKey: nodeUID ? `${namespace}/${node}/${nodeUID}` : undefined,
  });

  return {
    whepOn,
    whepPhase,
    whepQueued,
    whepPlaying: whepGranted && whepPhase === "playing",
    // Still frames stand in for WHEP; without WHEP each surface decides when it needs one.
    whepNeedsStill: whepOn && plan.requestSnapshot,
    requestMjpeg,
    liveGranted,
    streaming,
    cameraClock,
  };
}

import { useEffect, useRef, useState, type RefObject } from "react";
import { request } from "../../api";
import { cameraStreamPath, type CameraFps } from "../lib/cameraRequests";
import type { CameraView } from "../lib/cameras";
import { cameraWhepScheduler } from "../lib/cameraMediaScheduler";
import { phaseAfterWhepFailure, whepRetryBlocked, type WhepUiPhase } from "../lib/cameraWhepPlan";
import { startScheduledStationWhepPreview } from "../lib/cameraWhepSession";

export interface StationWhepInputs {
  leaseID: string;
  priority: "dialog" | "card";
  node: string;
  namespace: string;
  view: CameraView | undefined;
  fps: CameraFps;
  nodeUID?: string;
  enabled: boolean;
}

export function useStationWhep(
  videoRef: RefObject<HTMLVideoElement | null>,
  { leaseID, priority, node, namespace, view, fps, nodeUID, enabled }: StationWhepInputs,
) {
  const [granted, setGranted] = useState(false);
  const [phase, setPhase] = useState<WhepUiPhase>("off");
  const block = useRef<WhepUiPhase>("off");

  useEffect(() => {
    block.current = "off";
  }, [node, namespace, view]);

  useEffect(() => {
    if (!enabled) return;
    return cameraWhepScheduler.acquire(leaseID, priority, setGranted);
  }, [leaseID, priority, enabled]);

  useEffect(() => {
    if (!enabled || !granted || !view) return;
    if (whepRetryBlocked(block.current)) {
      setPhase(block.current);
      return;
    }
    const video = videoRef.current;
    if (!video) return;
    setPhase("connecting");
    const preview = startScheduledStationWhepPreview({
      streamPath: cameraStreamPath(node, namespace, view, fps, nodeUID),
      namespace,
      origin: window.location.origin,
      request,
      video,
      onPlaying: () => setPhase("playing"),
      onFailure: (failure) => {
        const next = phaseAfterWhepFailure(failure);
        if (next === "unauthorized") block.current = next;
        setPhase(next);
      },
    });
    return () => {
      void preview.stop();
    };
  }, [enabled, granted, node, namespace, view, fps, nodeUID, videoRef]);

  return { granted, phase };
}

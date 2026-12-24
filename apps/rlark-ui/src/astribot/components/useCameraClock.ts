import { useEffect, useRef } from "react";
import { requestJson } from "../../api";
import { camerasPath, type CameraMediaClient } from "../lib/cameraRequests";
import type { CamerasReport } from "../lib/cameras";
import { cameraClockSample, type CameraClock } from "../lib/cameraLatency";
import { pollWhileVisible } from "../lib/pollSerially";

const RECALIBRATE_MS = 15000;
const CACHE_MS = 60000;
// Each robot's last sample, so that a dialog opened from a card that streams shows its latency at once.
const clockCache = new Map<string, CameraClock>();

async function sampleBestClock(
  path: string,
  loadJson: CameraMediaClient["requestJson"],
  signal: AbortSignal,
): Promise<CameraClock | undefined> {
  let best: CameraClock | undefined;
  try {
    for (let i = 0; i < 3 && !signal.aborted; i++) {
      const sent = performance.now();
      const timeoutSignal = AbortSignal.any([signal, AbortSignal.timeout(2500)]);
      const report = await loadJson<CamerasReport>(path, { signal: timeoutSignal });
      if (!report.clock) break;
      const candidate = cameraClockSample(sent, performance.now(), report.clock);
      if (candidate && (!best || candidate.uncertaintyMs < best.uncertaintyMs)) best = candidate;
    }
  } catch {
    // A completed sample from this batch can still be used.
  }
  return best;
}

export function useCameraClock(
  node: string,
  namespace: string,
  enabled = true,
  options: { cacheKey?: string; path?: string; requestJson?: CameraMediaClient["requestJson"] } = {},
) {
  const sample = useRef<CameraClock | undefined>(undefined);
  const cacheKey = options.cacheKey ?? `${namespace}/${node}`;
  const path = options.path ?? camerasPath(node, namespace);
  const loadJson = options.requestJson ?? requestJson;
  useEffect(() => {
    if (!enabled) return;
    const cached = clockCache.get(cacheKey);
    const age = cached ? performance.now() - cached.sampledAt : Infinity;
    sample.current = age < CACHE_MS ? cached : undefined;
    const calibrate = async (signal: AbortSignal) => {
      const best = await sampleBestClock(path, loadJson, signal);
      if (signal.aborted) return;
      sample.current = best;
      if (best) clockCache.set(cacheKey, best);
      return RECALIBRATE_MS;
    };
    return pollWhileVisible(calibrate, {
      firstDelayMs: age < RECALIBRATE_MS ? RECALIBRATE_MS - age : undefined,
      onStop: () => { sample.current = undefined; },
    });
  }, [enabled, cacheKey, path, loadJson]);
  return sample;
}

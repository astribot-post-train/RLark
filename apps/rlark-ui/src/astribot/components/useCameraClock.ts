import { useEffect, useRef } from "react";
import { requestJson } from "../../api";
import { camerasPath, type CameraMediaClient } from "../lib/cameraRequests";
import type { CamerasReport } from "../lib/cameras";
import { cameraClockSample, type CameraClock } from "../lib/cameraLatency";

const RECALIBRATE_MS = 15000;
const CACHE_MS = 60000;
// Each robot's last sample, so that a card or dialog opened anew shows its latency at once.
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
    let active: AbortController | undefined;
    let retry = 0;
    const schedule = (delay: number) => {
      retry = window.setTimeout(() => void calibrate(), delay);
    };
    const calibrate = async () => {
      window.clearTimeout(retry);
      if (document.hidden || active) return;
      const controller = new AbortController();
      active = controller;
      const best = await sampleBestClock(path, loadJson, controller.signal);
      if (active !== controller) return;
      sample.current = best;
      if (best) clockCache.set(cacheKey, best);
      active = undefined;
      if (!document.hidden) schedule(RECALIBRATE_MS);
    };
    const stop = () => {
      active?.abort();
      active = undefined;
      sample.current = undefined;
      window.clearTimeout(retry);
    };
    const visibility = () => {
      if (document.hidden) stop();
      else void calibrate();
    };
    document.addEventListener("visibilitychange", visibility);
    const cached = clockCache.get(cacheKey);
    const age = cached ? performance.now() - cached.sampledAt : Infinity;
    if (age < CACHE_MS) sample.current = cached;
    if (age < RECALIBRATE_MS) schedule(RECALIBRATE_MS - age);
    else void calibrate();
    return () => {
      document.removeEventListener("visibilitychange", visibility);
      stop();
    };
  }, [enabled, cacheKey, path, loadJson]);
  return sample;
}

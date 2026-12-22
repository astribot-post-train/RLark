export interface CameraClock {
  offsetMs: number;
  uncertaintyMs: number;
  sampledAt: number;
}

type CameraClockReply = { received_ms: number; sent_ms: number };

// Translate the robot's wall clock to the browser's monotonic clock. Network
// delay can be asymmetric, so preserve the feasible offset interval.
export function cameraClockSample(
  browserSent: number,
  browserReceived: number,
  clock?: CameraClockReply,
): CameraClock | undefined {
  // The robot's own clock was set back between the two readings.
  if (!clock || clock.sent_ms < clock.received_ms) return undefined;
  const lower = clock.sent_ms - browserReceived;
  const upper = clock.received_ms - browserSent;
  const uncertaintyMs = (upper - lower) / 2;
  if (uncertaintyMs < 0 || uncertaintyMs > 100) return undefined;
  return {
    offsetMs: lower + uncertaintyMs,
    uncertaintyMs,
    sampledAt: browserReceived,
  };
}

export function cameraDisplayLatency(
  capturedAtMs: number | undefined,
  displayAt: number,
  clock?: CameraClock,
) {
  if (capturedAtMs === undefined || !clock) return undefined;
  const clockIsOld = displayAt - clock.sampledAt > 30000;
  const elapsedMs = displayAt + clock.offsetMs - capturedAtMs;
  if (clockIsOld || elapsedMs < 0 || elapsedMs > 15000) return undefined;
  return { elapsedMs, uncertaintyMs: clock.uncertaintyMs, displayAt };
}

// Whether a camera is shown over WHEP, and what a card requests in each phase of it. JPEG stays the default: a session
// is opened only when VITE_STATION_WHEP is exactly "1".
export type WhepFailureKind = "unauthorized" | "rate-limited" | "technical";

export interface WhepFailure {
  kind: WhepFailureKind;
  status?: number;
  detail: string;
}

export type WhepUiPhase =
  "off" | "connecting" | "playing" | "rate-limited" | "unauthorized" | "mjpeg";

export interface CameraTransportPlan {
  postWhep: boolean;
  requestSnapshot: boolean;
  requestMjpeg: boolean;
}

interface StationWhepEnvironment {
  VITE_STATION_WHEP?: string;
  VITE_STATION_WHEP_NODES?: string;
}

export function stationWhepEnabled(
  node: string,
  env: StationWhepEnvironment = import.meta.env as StationWhepEnvironment,
): boolean {
  if (env.VITE_STATION_WHEP !== "1" || !node) return false;
  const nodes =
    env.VITE_STATION_WHEP_NODES?.split(",")
      .map((value) => value.trim())
      .filter(Boolean) ?? [];
  return nodes.length === 0 || nodes.includes(node);
}

export function phaseAfterWhepFailure(failure: WhepFailure): WhepUiPhase {
  return failure.kind === "technical" ? "mjpeg" : failure.kind;
}

export function whepRetryBlocked(phase: WhepUiPhase): boolean {
  return phase === "unauthorized" || phase === "rate-limited";
}

// Snapshot is the first fallback. MJPEG is requested only after a technical
// failure, and the existing scheduler still decides whether a slot exists.
// 401/403 request neither. 429 stays on the snapshot and does not ask for MJPEG.
export function cameraTransportPlan(input: {
  whepEnabled: boolean;
  phase: WhepUiPhase;
  mjpegGranted: boolean;
}): CameraTransportPlan {
  const { whepEnabled, phase, mjpegGranted } = input;
  if (!whepEnabled || phase === "mjpeg")
    return { postWhep: false, requestSnapshot: !mjpegGranted, requestMjpeg: whepEnabled || mjpegGranted };
  return { postWhep: phase === "connecting", requestSnapshot: phase === "rate-limited", requestMjpeg: false };
}

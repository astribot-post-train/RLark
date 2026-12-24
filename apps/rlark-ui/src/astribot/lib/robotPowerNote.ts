import type { RobotRollCallPhase } from "../api.js";
import { parseAnnotation } from "./annotation.js";

// The last home movement as the robot's power service reports it; at is when the phase began, by the robot's clock.
export interface RobotPoseReport {
  phase: "moving" | "stopping" | "arrived" | "stopped" | "failed";
  reason: string;
  at: number;
}

// The power service's annotation rlark.io/power. waiting: why the robot is not converging on the desired state now (in
// use, the 10-second wait after a power-off, a pressed emergency stop, the vendor's service). errors: the vendor's codes.
export function robotPowerNote(annotation?: string): {
  waiting?: string;
  errors?: string[];
  // Why a robot wanted home is not moving there.
  pose_waiting?: string | null;
  pose?: RobotPoseReport | null;
  roll_call?: {
    available?: boolean;
    request_id?: string;
    node_uid?: string;
    phase?: RobotRollCallPhase;
    reason?: string;
  } | null;
} {
  return parseAnnotation(annotation, {});
}

// The vendor codes behind a robot not being what is wanted: the errors of its fault, or the last error codes a driver
// that falls at once fell on (waiting "…; last error codes 12244050"); "" for none.
export function robotPowerCodes(annotation?: string): string {
  const power = robotPowerNote(annotation);
  return power.errors?.length
    ? power.errors.join(",")
    : (power.waiting?.match(/last error codes ([\d,]+)/)?.[1] ?? "");
}

import type { RobotRollCallPhase } from "../api.js";
import { parseJSON } from "./parseJSON.js";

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
  // The codes a driver that falls at once fell on, while its next start waits.
  last_errors?: string[];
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
  return parseJSON(annotation, {});
}

// The vendor codes behind a robot not being what is wanted, those of its fault first; "" for none.
export function robotPowerCodes(annotation?: string): string {
  const { errors = [], last_errors = [] } = robotPowerNote(annotation);
  return (errors.length ? errors : last_errors).join(",");
}

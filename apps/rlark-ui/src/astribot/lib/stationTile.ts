import type { StationItem } from "../api.js";
import { vendorHolds } from "./robotHolder.js";
import { robotPowerDesired, robotPowerState, type RobotPowerDesired, type RobotPowerState } from "./robotPower.js";
import { stationPhase, type StationPhase } from "./stationDisplay.js";

export interface StationTileState {
  phase: StationPhase;
  // Its vendor holds the robot (rlark.io/robot-holder).
  held: boolean;
  online: boolean;
  // RLark holds the robot but the plane does not see it: the power and camera states on its Node
  // are its last report, so its card says offline instead of repeating them as if they were live.
  offline: boolean;
  power: RobotPowerState | "";
  desired: RobotPowerDesired;
}

// What every part of a robot's card asks about it.
export function stationTileState(station: StationItem, labels?: Record<string, string>): StationTileState {
  const phase = stationPhase(station);
  const held = vendorHolds(labels);
  return {
    phase,
    held,
    online: phase === "Bound" && !held,
    offline: phase !== "Bound" && !held,
    power: robotPowerState(labels),
    desired: robotPowerDesired(labels),
  };
}

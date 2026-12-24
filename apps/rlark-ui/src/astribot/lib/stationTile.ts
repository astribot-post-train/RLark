import type { StationItem } from "../api.js";
import { bilingual } from "../i18n.js";
import { vendorHolds } from "./robotHolder.js";
import {
  robotPowerDesired, robotPowerShortLabel, robotPowerState, type RobotPowerDesired, type RobotPowerState,
} from "./robotPower.js";
import { stationPhase, type StationPhase } from "./stationDisplay.js";

export interface StationTileState {
  phase: StationPhase;
  // Its vendor holds the robot (rlark.io/robot-holder).
  held: boolean;
  online: boolean;
  // RLark holds the robot but the plane does not see it: the power and camera states on its Node
  // are its last report, so its card says offline instead of repeating them as if they were live.
  offline: boolean;
  // A Run holds the robot (rlark.io/robot-claim).
  claimed: boolean;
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
    claimed: Boolean(labels?.["rlark.io/robot-claim"]),
    power: robotPowerState(labels),
    desired: robotPowerDesired(labels),
  };
}

// The pill of the power a robot reports, on its card and its table row; tone "none" is a robot that has not reported.
export function actualPowerPill({ power, offline }: StationTileState, zh: boolean): { tone: string; text: string } {
  const t = bilingual(zh);
  if (offline) return { tone: "offline", text: t("离线", "Offline") };
  const alert = power === "fault" || power === "estop";
  return {
    tone: alert ? "alert" : power || "none",
    text: robotPowerShortLabel(power, zh) || t("未上报", "No report"),
  };
}

// Why a robot's card has neither live pictures nor controls that reach it; undefined when it has.
export function tilePlaceholder({ held, offline }: StationTileState, zh: boolean): string | undefined {
  const t = bilingual(zh);
  if (held) return t("归厂商使用", "Held by its vendor");
  return offline ? t("离线", "Offline") : undefined;
}

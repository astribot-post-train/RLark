import type { ReactNode } from "react";
import type { RobotPowerRequest } from "../components/useRobotPower";
import { bilingual } from "../i18n";
import {
  robotPowerActionWait, robotPowerActions, robotPowerCodes, robotPowerStateNote,
  type RobotPowerAction, type RobotPowerActionItem,
} from "../lib/robotPower.js";
import { tilePlaceholder, type StationTileState } from "../lib/stationTile";
import { vendorCodesLabel } from "../lib/vendorCodes";
import { RobotPowerButton } from "./RobotPowerButton";

export interface StationPower {
  pending: boolean;
  press: (action: RobotPowerAction, label: string) => void;
  request?: RobotPowerRequest;
}

const actionGroups: { key: RobotPowerActionItem["group"]; label: [zh: string, en: string] }[] = [
  { key: "power", label: ["电源", "Power"] },
  { key: "driver", label: ["驱动", "Driver"] },
];

function PowerActions({ tile, power, disabled, zh }: {
  tile: StationTileState;
  power: StationPower;
  disabled: boolean;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const placeholder = tilePlaceholder(tile, zh);
  return actionGroups.map((group) => (
    <div key={group.key} className={`station-tile-action-group is-${group.key}`} role="group" aria-label={t(...group.label)}>
      {robotPowerActions.filter((item) => item.group === group.key).map((item) => (
        <RobotPowerButton
          key={item.action} item={item} powerNow={tile.power} unavailable={placeholder} disabled={disabled}
          hint={robotPowerActionWait(item.action, zh)} className="station-tile-action" zh={zh} onPress={power.press}
        />
      ))}
    </div>
  ));
}

// The vendor's codes when they say why the driver is not up: a fault, or a driver that falls again each time.
function vendorCodeNote({ power, desired }: StationTileState, powerNote: string | undefined, zh: boolean): string {
  const t = bilingual(zh);
  const codes = robotPowerCodes(powerNote);
  const driverKeepsStopping = power === "powered" && desired === "ready";
  if (!codes || (power !== "fault" && !driverKeepsStopping)) return "";
  const symptom = driverKeepsStopping ? t("驱动起不来，", "The driver does not stay up, ") : "";
  return `${symptom}${t("厂商码", "vendor codes")} ${vendorCodesLabel(codes, zh)}`;
}

// The line under the buttons: why the robot is not ready, whose Run an action would interrupt, and
// the vendor's codes.
function tileStateNote(
  tile: StationTileState,
  labels: Record<string, string> | undefined,
  annotations: Record<string, string> | undefined,
  zh: boolean,
): string {
  if (tile.held) return "";
  const t = bilingual(zh);
  return [
    robotPowerStateNote(tile.power, zh),
    // RLark is bound by no Run: its controls stay usable and interrupt the Run that holds the robot.
    labels?.["rlark.io/robot-claim"] && t(
      "Run 占用中，RLark 的上下电、驱动和回位会打断它",
      "A Run holds the robot; RLark's power, driver and home controls interrupt it",
    ),
    vendorCodeNote(tile, annotations?.["rlark.io/power"], zh),
  ].filter(Boolean).join(t("；", "; "));
}

// The robot's power and driver buttons, the page's own after them, and the line that explains them.
export function StationTileActions({ tile, power, powerDisabled = false, labels, annotations, zh, children }: {
  tile: StationTileState;
  power: StationPower;
  powerDisabled?: boolean;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
  zh: boolean;
  children: ReactNode;
}) {
  const stateNote = tileStateNote(tile, labels, annotations, zh);
  return (
    <div className="station-tile-actions">
      <PowerActions tile={tile} power={power} disabled={powerDisabled} zh={zh} />
      {children}
      {stateNote && <small className="station-tile-action-note">{stateNote}</small>}
    </div>
  );
}

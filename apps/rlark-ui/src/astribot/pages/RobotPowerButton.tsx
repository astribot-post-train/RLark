import { bilingual } from "../i18n";
import {
  robotPowerActionBlocked, type RobotPowerAction, type RobotPowerActionItem, type RobotPowerState,
} from "../lib/robotPower";

// A power or driver button of a robot's card or table row. One the robot's state cannot act on is disabled and says
// why; unavailable is a reason that comes before the state's own.
export function RobotPowerButton({ item, powerNow, unavailable, disabled, hint, className, zh, onPress }: {
  item: RobotPowerActionItem;
  powerNow: RobotPowerState | "";
  unavailable?: string;
  disabled: boolean;
  hint?: string;
  className?: string;
  zh: boolean;
  onPress: (action: RobotPowerAction, label: string) => void;
}) {
  const { action } = item;
  const label = bilingual(zh)(item.zh, item.en);
  const blocked = unavailable ?? robotPowerActionBlocked(action, powerNow, zh);
  return (
    <button
      type="button" className={className}
      disabled={disabled || Boolean(blocked)}
      title={blocked || hint || label}
      onClick={() => onPress(action, label)}
    >
      {label}
    </button>
  );
}

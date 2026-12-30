import type { ComponentProps } from "react";
import { House, X } from "lucide-react";
import type { StationItem } from "../api";
import { homeCaution, RobotControls } from "../components/RobotControls";
import { RobotHolderBar } from "../components/RobotHolderSwitch";
import type { RobotPower } from "../components/useRobotPower";
import { bilingual } from "../i18n";
import { StationGroupToggle } from "./StationsSharedView";
import { keyOf, selectionKey } from "../lib/stationKeys";
import type { StationView } from "./stationView";
import type { useRobotFleetToggles } from "./useRobotFleetToggles";
import type { StationFleet } from "./useStationFleet";
import type { StationSelection } from "./useStationsViewState";

type FleetToggles = ReturnType<typeof useRobotFleetToggles>;

// The desired pose of the chosen robots, and which of them are not there yet.
function DesiredPoseControl({
  chosenCount,
  toggles: { poseDesiredHome, poseDesiredPending, notHome, toggleDesiredPose },
  zh,
}: {
  chosenCount: number;
  toggles: FleetToggles;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const poseTitle = t(
    `把选中的机器人设为期望回位：空闲且驱动在跑时自动回位，没到位会重试；外部控制或 Run 接手后退出，再按一次恢复（Run 占用中时打断它回位一次）。点亮时再点取消。${homeCaution(zh)}`,
    `Want the chosen robots home: each homes by itself whenever idle and ready, and tries again until there; external control or a Run takes it out, a press takes it back (interrupting a Run to home it once). Press again while lit to allow any pose. ${homeCaution(zh)}`,
  );
  const poseLabel = poseDesiredHome
    ? t(`期望回位中（${chosenCount} 台）`, `Wanted home (${chosenCount})`)
    : t(`期望回位（${chosenCount} 台）`, `Want home (${chosenCount})`);
  return (
    <>
      <button
        type="button"
        className={poseDesiredHome ? "primary-button" : "secondary-button"}
        aria-pressed={poseDesiredHome}
        disabled={poseDesiredPending || !chosenCount}
        title={poseTitle}
        onClick={() => void toggleDesiredPose()}
      >
        <House size={14} />
        {poseLabel}
      </button>
      {notHome.length > 0 && (
        <small className="stations-not-home" role="status" title={notHome.join("\n")}>
          {t(`未回位 ${notHome.length} 台`, `${notHome.length} not home`)}
        </small>
      )}
    </>
  );
}

type SelectionProps = {
  fleet: StationFleet;
  selection: StationSelection;
  toggles: FleetToggles;
  power: RobotPower;
  zh: boolean;
  onAddToWall: (robotKeys: string[]) => void;
};

// What can be done with the robots chosen among those the filters leave.
function ChosenRobotControls({ fleet, selection, toggles, power, zh, onAddToWall }: SelectionProps) {
  const { entries, chosenEntries, holderItems } = fleet;
  const t = bilingual(zh);
  const selectVisible = () =>
    selection.setChosen(
      (current) => new Set([...current, ...fleet.visibleRobots.map(selectionKey)]),
    );
  return (
    <>
      <button
        type="button"
        className="secondary-button"
        disabled={chosenEntries.length === entries.length}
        onClick={selectVisible}
      >
        {t(`选中筛选出的 ${entries.length} 台`, `Select ${entries.length} matching`)}
      </button>
      <button
        type="button"
        className="secondary-button"
        disabled={!selection.chosen.size}
        onClick={() => selection.setChosen(new Set())}
      >
        {t("清空选择", "Clear selection")}
      </button>
      <button
        type="button"
        className="secondary-button"
        disabled={!chosenEntries.length}
        onClick={() => onAddToWall(fleet.chosenItems.map(selectionKey))}
      >
        {t("加入监控墙", "Add to camera wall")}
      </button>
      <RobotControls
        robots={entries}
        chosen={chosenEntries}
        power={power}
        zh={zh}
        showMessage={false}
        showCount={entries.length !== holderItems.length}
        showStop={false}
        showHome={false}
      />
      <DesiredPoseControl chosenCount={chosenEntries.length} toggles={toggles} zh={zh} />
    </>
  );
}

function MuteCallsButton({ toggles, disabled, zh }: { toggles: FleetToggles; disabled: boolean; zh: boolean }) {
  const { callsMuted, muting } = toggles;
  const t = bilingual(zh);
  return (
    <button
      type="button"
      className={callsMuted ? "primary-button" : "secondary-button"}
      aria-pressed={callsMuted}
      disabled={muting || disabled}
      title={t(
        "期望状态：点亮后所有机器人的呼叫只亮红灯不播报，再点一次恢复红灯+播报（无需选中）",
        "Desired mute: when lit, all robot calls show red lamp without voice; press again to restore voice (no selection needed)",
      )}
      onClick={() => void toggles.muteCalls()}
    >
      {callsMuted ? t("呼叫已静音", "Calls muted") : t("呼叫静音", "Mute calls")}
    </button>
  );
}

export function StationsSelectionBar({
  clusterHeadings,
  stationOf,
  showControls = true,
  onCloseBatch,
  ...robotProps
}: SelectionProps & {
  // The clusters' folding headings, where the view shows none itself.
  clusterHeadings: ({ id: string } & ComponentProps<typeof StationGroupToggle>)[];
  stationOf: (item: StationItem) => StationView;
  showControls?: boolean;
  onCloseBatch?: () => void;
}) {
  const { fleet, selection, toggles, zh } = robotProps;
  const { holderItems } = fleet;
  const chosenHolders = holderItems.filter((item) => selection.chosen.has(selectionKey(item)));
  const t = bilingual(zh);
  return (
    <>
      {showControls && (
        <div className="stations-selection" role="region" aria-label={t("批量操作", "Batch actions")}>
          <RobotHolderBar
            nodes={holderItems.map((item) => stationOf(item).holder!.node)}
            chosen={new Set(chosenHolders.map(keyOf))}
            zh={zh}
            onChoose={(keys, on) =>
              holderItems
                .filter((item) => keys.includes(keyOf(item)))
                .forEach((item) => selection.choose(item, on))
            }
          />
          {fleet.entries.length > 0 && <ChosenRobotControls {...robotProps} />}
          <MuteCallsButton toggles={toggles} disabled={!fleet.heldRobots.length} zh={zh} />
          {onCloseBatch && (
            <button
              type="button"
              className="icon-button stations-selection-close"
              aria-label={t("收起批量栏", "Hide batch bar")}
              title={t("收起批量栏", "Hide batch bar")}
              onClick={onCloseBatch}
            >
              <X size={14} aria-hidden="true" />
            </button>
          )}
        </div>
      )}
      {clusterHeadings.length > 0 && (
        <div
          className="stations-table-clusters"
          role="group"
          aria-label={t("折叠集群", "Collapse clusters")}
        >
          {clusterHeadings.map(({ id, ...heading }) => (
            <StationGroupToggle key={id} {...heading} />
          ))}
        </div>
      )}
    </>
  );
}

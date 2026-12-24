import { House } from "lucide-react";
import { homeCaution, RobotControls } from "../components/RobotControls";
import { RobotHolderBar } from "../components/RobotHolderSwitch";
import { bilingual } from "../i18n";
import { StationGroupToggle } from "./StationsSharedView";
import { keyOf, selectionKey } from "../lib/stationKeys";
import type { StationsPageModel } from "./useStationsPage";

// The desired pose of the chosen robots, and which of them are not there yet.
function DesiredPoseControl({
  chosenCount,
  toggles: { poseDesiredHome, poseDesiredPending, notHome, toggleDesiredPose },
  zh,
}: {
  chosenCount: number;
  toggles: StationsPageModel["toggles"];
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

// What can be done with the robots chosen among those the filters leave.
function ChosenRobotControls({ page }: { page: StationsPageModel }) {
  const { fleet, selection, viewState, actions, zh } = page;
  const { entries, chosenEntries, holderItems } = fleet;
  const { power } = actions;
  const t = bilingual(zh);
  const selectVisible = () =>
    selection.setChosen(
      (current) => new Set([...current, ...fleet.visibleRobots.map(selectionKey)]),
    );
  const addToWall = () => {
    viewState.setWallKeys(
      (current) => new Set([...current, ...fleet.chosenItems.map(selectionKey)]),
    );
    viewState.changeView("wall");
  };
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
        onClick={addToWall}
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
      <DesiredPoseControl chosenCount={chosenEntries.length} toggles={page.toggles} zh={zh} />
    </>
  );
}

export function StationsSelectionBar({ page }: { page: StationsPageModel }) {
  const { fleet, selection, toggles, zh } = page;
  const { holderItems, heldRobots, groups } = fleet;
  const { callsMuted, muting } = toggles;
  const t = bilingual(zh);
  const chosenHolders = holderItems.filter((item) => selection.chosen.has(selectionKey(item)));
  return (
    <>
      <div className="stations-selection">
        <RobotHolderBar
          nodes={holderItems.map((item) => page.stationOf(item).holderNode)}
          chosen={new Set(chosenHolders.map(keyOf))}
          zh={zh}
          onChoose={(keys, on) =>
            holderItems
              .filter((item) => keys.includes(keyOf(item)))
              .forEach((item) => selection.choose(item, on))
          }
        />
        {fleet.entries.length > 0 && <ChosenRobotControls page={page} />}
        <button
          type="button"
          className={callsMuted ? "primary-button" : "secondary-button"}
          aria-pressed={callsMuted}
          disabled={muting || !heldRobots.length}
          title={t(
            "期望状态：点亮后所有机器人的呼叫只亮红灯不播报，再点一次恢复红灯+播报（无需选中）",
            "Desired mute: when lit, all robot calls show red lamp without voice; press again to restore voice (no selection needed)",
          )}
          onClick={() => void toggles.muteCalls()}
        >
          {callsMuted ? t("呼叫已静音", "Calls muted") : t("呼叫静音", "Mute calls")}
        </button>
      </div>
      {page.view === "table" && groups.size > 0 && (
        <div
          className="stations-table-clusters"
          role="group"
          aria-label={t("折叠集群", "Collapse clusters")}
        >
          {[...groups.values()].map((group) => (
            <StationGroupToggle key={group.id} {...page.groupToggle(group)} />
          ))}
        </div>
      )}
    </>
  );
}

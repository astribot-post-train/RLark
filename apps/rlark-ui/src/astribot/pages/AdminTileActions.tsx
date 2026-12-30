import { RobotPoseButton, RobotStopButton } from "../components/RobotControls";
import { RobotRollCall } from "../components/RobotRollCall";
import type { useRobotCommands } from "../components/useRobotCommands";
import { bilingual } from "../i18n";
import { restartBlockedReason, restartUnfinished, type StationRestart } from "../lib/nodeRestart";
import type { DesiredPoseView } from "../lib/robotPose";
import { tilePlaceholder, type StationTileState } from "../lib/stationTile";
import { StationTileActions } from "./StationTileActions";
import type { TileCard, TileCommands } from "./stationTileCard";

function DesiredHomeButton({ commands, desiredPose, disabled, zh }: {
  commands: ReturnType<typeof useRobotCommands>;
  desiredPose?: DesiredPoseView;
  disabled: boolean;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const { wantsHome } = commands;
  const wantHome = t("期望回位", "Want home");
  return (
    <button
      type="button" className={`station-tile-action${wantsHome ? " is-active" : ""}`}
      aria-pressed={wantsHome} disabled={commands.homePending || disabled}
      title={wantsHome
        ? `${desiredPose?.text ?? ""}${t("。点击取消期望回位（允许任意姿势）", ". Click to allow any pose")}`
        : t("点击设为期望回位：AstriGuard 检测到未回位时自动回位", "Set desired pose to HOME: AstriGuard automatically homes when idle and away")}
      onClick={() => void commands.toggleHome()}
    >
      {wantsHome ? (desiredPose?.short ?? wantHome) : wantHome}
    </button>
  );
}

function RestartAction({ restart, blocked, powerPending, zh }: {
  restart: StationRestart;
  blocked: string;
  powerPending: boolean;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <div
      className={`station-tile-action-group is-restart${blocked ? " is-blocked" : ""}`}
      role="group" aria-label={t("整机", "Machine")}
    >
      <button
        type="button" className="station-tile-action is-restart"
        disabled={powerPending || restart.pending || Boolean(blocked)}
        title={blocked || t(
          "写入一次性 Node 标签 rlark.io/restart-request：robot tuner 按节点配置、急停与故障条件执行一次（节点只差 kubelet 重启时只重启 kubelet），结果写进 rlark.io/restart-request-state",
          "Writes the one-shot Node label rlark.io/restart-request: the robot tuner runs it once under its node-profile, emergency-stop and fault guards (only kubelet when that is all the node profile needs) and records the outcome in rlark.io/restart-request-state",
        )}
        onClick={restart.start}
      >
        {restart.pending ? t("提交中…", "Requesting…") : t("整机重启", "Restart")}
      </button>
    </div>
  );
}

// The administrator's buttons. The roll call says why it cannot reach the robot (its vendor holds it, it is offline, a
// restart is under way or its driver is not up).
export function AdminTileActions({ card, tile, robot, restart }: {
  card: TileCard;
  tile: StationTileState;
  robot: TileCommands;
  restart?: StationRestart;
}) {
  const { station, labels, power, zh } = card;
  const { commands, poseRobot, desiredPose } = robot;
  const t = bilingual(zh);
  const restartBlocked = restart ? restartBlockedReason(restart, zh) : "";
  const restarting = restart !== undefined && (restart.pending || restartUnfinished(restart));
  const driverBlocked = tile.power !== "ready" ? t("驱动未就绪", "Driver not ready") : "";
  return (
    <StationTileActions card={card} tile={tile} powerDisabled={restarting}>
      <div className="station-tile-action-group is-pose" role="group" aria-label={t("回位", "Home")}>
        <DesiredHomeButton commands={commands} desiredPose={desiredPose} disabled={!tile.online} zh={zh} />
        <RobotPoseButton robots={[poseRobot]} zh={zh} />
        <RobotStopButton robots={[poseRobot]} zh={zh} disabled={tile.held} />
        <RobotRollCall
          key={station.spec.nodeUID} node={poseRobot.node} namespace={poseRobot.namespace}
          uid={station.spec.nodeUID} number={labels?.["rlark.io/robot-id"]} powerNote={poseRobot.powerNote} zh={zh}
          blocked={tilePlaceholder(tile, zh) || restartBlocked || driverBlocked}
        />
      </div>
      {restart?.available && (
        <RestartAction restart={restart} blocked={restartBlocked} powerPending={power.pending} zh={zh} />
      )}
    </StationTileActions>
  );
}

import { RobotPoseButton, RobotStopButton } from "../components/RobotControls";
import { RobotRollCall } from "../components/RobotRollCall";
import type { useRobotCommands } from "../components/useRobotCommands";
import { bilingual } from "../i18n";
import type { StationRestart } from "../lib/nodeRestart";
import type { DesiredPoseView } from "../lib/robotPose";
import type { ControlledRobot } from "../lib/robotPower.js";
import type { StationTileState } from "../lib/stationTile";
import { StationTileActions, type StationPower } from "./StationTileActions";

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
        : t("点击设为期望回位：RLark 检测到未回位时自动回位", "Set desired pose to HOME: RLark automatically homes when idle and away")}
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

// The administrator's buttons. placeholder says why none of them can reach the robot (its vendor holds it, or it is
// offline).
export function AdminTileActions({
  tile, placeholder, poseRobot, uid, labels, annotations, desiredPose, commands, power, restart, zh,
}: {
  tile: StationTileState;
  placeholder?: string;
  poseRobot: ControlledRobot;
  uid: string;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
  desiredPose?: DesiredPoseView;
  commands: ReturnType<typeof useRobotCommands>;
  power: StationPower;
  restart?: StationRestart;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const requestPhase = restart?.request?.phase;
  const restartUnfinished = requestPhase !== undefined && requestPhase !== "done" && requestPhase !== "failed";
  const restartBlocked = restart?.blocked || (restartUnfinished
    ? t(
        "这次重启还没有结束，等它结束或失败后再提交新的请求",
        "This restart has not finished; wait for it to end or fail before asking again",
      )
    : "");
  return (
    <StationTileActions
      tile={tile} power={power} powerDisabled={Boolean(restart?.pending) || restartUnfinished}
      labels={labels} annotations={annotations} zh={zh}
    >
      <div className="station-tile-action-group is-pose" role="group" aria-label={t("回位", "Home")}>
        <DesiredHomeButton commands={commands} desiredPose={desiredPose} disabled={!tile.online} zh={zh} />
        <RobotPoseButton robots={[poseRobot]} zh={zh} />
        <RobotStopButton robots={[poseRobot]} zh={zh} disabled={tile.held} />
        <RobotRollCall
          key={uid} node={poseRobot.node} namespace={poseRobot.namespace}
          uid={uid} number={labels?.["rlark.io/robot-id"]} powerNote={poseRobot.powerNote} zh={zh}
          blocked={placeholder || restartBlocked || (tile.power !== "ready" ? t("驱动未就绪", "Driver not ready") : "")}
        />
      </div>
      {restart?.available && (
        <RestartAction restart={restart} blocked={restartBlocked} powerPending={power.pending} zh={zh} />
      )}
    </StationTileActions>
  );
}

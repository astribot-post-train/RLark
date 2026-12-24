import type { ReactNode } from "react";
import { RobotPoseButton, RobotStopButton } from "../components/RobotControls";
import { RobotRollCall } from "../components/RobotRollCall";
import type { useRobotCommands } from "../components/useRobotCommands";
import type { RobotPowerRequest } from "../components/useRobotPower";
import { bilingual } from "../i18n";
import type { ControlledRobot } from "../lib/controlledRobot";
import type { NodeRestartObservation, NodeRestartOutstanding, NodeRestartProgress } from "../lib/nodeRestart";
import type { DesiredPoseView } from "../lib/robotPose";
import {
  robotPowerActionBlocked, robotPowerActionWait, robotPowerActions,
  robotPowerStateNote, type RobotPowerAction, type RobotPowerActionItem,
} from "../lib/robotPower.js";
import { robotPowerCodes } from "../lib/robotPowerNote.js";
import type { StationTileState } from "../lib/stationTile";
import { vendorCodesLabel } from "../lib/vendorCodes";

export interface StationPower {
  pending: boolean;
  press: (action: RobotPowerAction, label: string) => void;
  request?: RobotPowerRequest;
}

// Whole-machine restart: a one-shot Node label the robot's tuner acts on once.
export interface StationRestart {
  available: boolean;
  pending: boolean;
  blocked?: string;
  request?: NodeRestartProgress;
  outstanding?: NodeRestartOutstanding;
  observation?: NodeRestartObservation;
  start: () => void;
}

const actionGroups: { key: RobotPowerActionItem["group"]; label: [zh: string, en: string] }[] = [
  { key: "power", label: ["电源", "Power"] },
  { key: "driver", label: ["驱动", "Driver"] },
];

function PowerActions({ tile, placeholder, power, disabled, zh }: {
  tile: StationTileState;
  placeholder?: string;
  power: StationPower;
  disabled: boolean;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const powerNow = tile.power;
  return actionGroups.map((group) => (
    <div key={group.key} className={`station-tile-action-group is-${group.key}`} role="group" aria-label={t(...group.label)}>
      {robotPowerActions.filter((item) => item.group === group.key).map((item) => {
        const { action } = item;
        const label = t(item.zh, item.en);
        const blocked = placeholder ?? robotPowerActionBlocked(action, powerNow, zh);
        return (
          <button
            key={action} type="button" className="station-tile-action"
            disabled={disabled || Boolean(blocked)}
            title={blocked || robotPowerActionWait(action, zh)}
            onClick={() => power.press(action, label)}
          >
            {label}
          </button>
        );
      })}
    </div>
  ));
}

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

// The line under the buttons: why the robot is not ready, whose Run an action would interrupt, and
// the vendor's codes when they say why the driver is not up.
function tileStateNote(
  { held, power: powerNow, desired }: StationTileState,
  labels: Record<string, string> | undefined,
  annotations: Record<string, string> | undefined,
  zh: boolean,
): string {
  if (held) return "";
  const t = bilingual(zh);
  const codes = robotPowerCodes(annotations?.["rlark.io/power"]);
  const driverKeepsStopping = powerNow === "powered" && desired === "ready";
  const codesShown = codes && (powerNow === "fault" || driverKeepsStopping);
  return [
    robotPowerStateNote(powerNow, zh),
    // RLark is bound by no Run: its controls stay usable and interrupt the Run that holds the robot.
    labels?.["rlark.io/robot-claim"] && t(
      "Run 占用中，RLark 的上下电、驱动和回位会打断它",
      "A Run holds the robot; RLark's power, driver and home controls interrupt it",
    ),
    codesShown && [
      driverKeepsStopping && t("驱动起不来，", "The driver does not stay up, "),
      `${t("厂商码", "vendor codes")} ${vendorCodesLabel(codes, zh)}`,
    ].filter(Boolean).join(""),
  ].filter(Boolean).join(t("；", "; "));
}

// The robot's buttons. placeholder says why none of them can reach it (its vendor holds it, or it is offline).
export function StationTileActions({
  tile, placeholder, poseRobot, uid, labels, annotations, desiredPose, commands, power, restart, admin, guestActions, zh,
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
  admin: boolean;
  guestActions?: ReactNode;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const powerNow = tile.power;
  const requestPhase = restart?.request?.phase;
  const restartActive = requestPhase !== undefined && requestPhase !== "done" && requestPhase !== "failed";
  const restartBlocked = restart?.blocked || (restartActive
    ? t(
        "这次重启还没有结束，等它结束或失败后再提交新的请求",
        "This restart has not finished; wait for it to end or fail before asking again",
      )
    : "");
  const stateNote = tileStateNote(tile, labels, annotations, zh);
  return (
    <div className="station-tile-actions">
      <PowerActions
        tile={tile} placeholder={placeholder} power={power}
        disabled={Boolean(restart?.pending) || restartActive} zh={zh}
      />
      {admin && (
        <div className="station-tile-action-group is-pose" role="group" aria-label={t("回位", "Home")}>
          <DesiredHomeButton commands={commands} desiredPose={desiredPose} disabled={!tile.online} zh={zh} />
          <RobotPoseButton robots={[poseRobot]} zh={zh} />
          <RobotStopButton robots={[poseRobot]} zh={zh} disabled={tile.held} />
          <RobotRollCall
            key={uid} node={poseRobot.node} namespace={poseRobot.namespace}
            uid={uid} number={labels?.["rlark.io/robot-id"]} powerNote={poseRobot.powerNote} zh={zh}
            blocked={placeholder || restartBlocked || (powerNow !== "ready" ? t("驱动未就绪", "Driver not ready") : "")}
          />
        </div>
      )}
      {guestActions}
      {admin && restart?.available && (
        <RestartAction restart={restart} blocked={restartBlocked} powerPending={power.pending} zh={zh} />
      )}
      {stateNote && <small className="station-tile-action-note">{stateNote}</small>}
    </div>
  );
}

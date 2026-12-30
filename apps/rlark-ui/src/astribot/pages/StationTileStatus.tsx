import type { ReactNode } from "react";
import type { RobotPowerRequest } from "../components/useRobotPower";
import type { useRobotCommands } from "../components/useRobotCommands";
import { RobotPoseStatus } from "../components/RobotControls";
import { bilingual, type ZhEn } from "../i18n";
import { outstandingRestartText, restartProgressText, type StationRestart } from "../lib/nodeRestart";
import { robotPowerActionTiming, robotPowerActionWait } from "../lib/robotPower.js";
import type { RobotRejoinObservation } from "../lib/robotRejoinTask";
import { headsetState, parseRobotVR } from "../lib/robotVR";
import { actualPowerPill, type StationTileState } from "../lib/stationTile";
import type { TileCard, TileCommands } from "./stationTileCard";

const desiredPowerLabels: Record<StationTileState["desired"], ZhEn> = {
  ready: ["运行", "Run"],
  powered: ["已上电", "Powered"],
  off: ["下电", "Off"],
};

// The parts of a note that there are.
const joined = (...parts: (string | undefined)[]) => parts.filter(Boolean).join(" · ");

const mutedPowerTones = new Set(["offline", "none", "off", "unknown"]);

// What a just-sent power request reads on its card: the command on its way, then the Gateway's
// acceptance, then what the robot itself reports within the action's bounded window.
function powerRequestText(request: RobotPowerRequest, zh: boolean): { text: string; title: string } {
  const t = bilingual(zh);
  const waiting = request.waiting && `${t("电源服务", "Power service")}: ${request.waiting}`;
  switch (request.phase) {
    case "sending":
      return { text: t("请求中…", "Sending…"), title: t("命令正在发送", "The command is on its way") };
    case "accepted":
      return {
        text: joined(t("已受理", "Accepted"), request.waiting || robotPowerActionTiming(request.action, zh)),
        title: joined(
          t("Gateway 已受理，机器人还没上报到目标状态", "Accepted by the Gateway; the robot has not reported the target state yet"),
          robotPowerActionWait(request.action, zh),
          waiting,
        ),
      };
    case "observed":
      return { text: t("已生效", "Applied"), title: t("机器人已上报目标状态", "The robot reports the target state") };
    case "unconfirmed":
      return {
        text: t("已受理，未观测到", "Accepted, not observed"),
        title: joined(
          t("限时内没有观测到目标状态", "The target state was not observed in time"),
          waiting || t("原因见节点注解 rlark.io/power 的 waiting", "See the Node annotation rlark.io/power (waiting)"),
        ),
      };
    case "failed":
      return { text: t("失败", "Failed"), title: request.error || t("命令失败", "The command failed") };
  }
}

function DockNote({ className, alert = false, title, children }: {
  className: string;
  alert?: boolean;
  title?: string;
  children: ReactNode;
}) {
  return <small className={className} role={alert ? "alert" : "status"} title={title}>{children}</small>;
}

export function PowerPills({ tile, zh }: { tile: StationTileState; zh: boolean }) {
  const t = bilingual(zh);
  const { tone, text } = actualPowerPill(tile, zh);
  return (
    <>
      <span className="station-tile-pill is-desired">
        <small>{t("期望", "Desired")}</small>
        <strong>{t(...desiredPowerLabels[tile.desired])}</strong>
      </span>
      <span className={`station-tile-pill is-actual is-${tone}`}>
        <small>{t("实际", "Actual")}</small>
        <strong className={mutedPowerTones.has(tone) ? "is-muted" : ""}>{text}</strong>
      </span>
    </>
  );
}

function HeadsetPill({ report, zh }: { report?: string; zh: boolean }) {
  const headset = parseRobotVR(report)?.headsets[0];
  if (!headset) return null;
  const view = headsetState(headset, zh);
  return (
    <span className={`station-tile-pill is-vr is-${view.tone}`} title={`${headset.name} ${headset.serial}`}>
      <small>VR</small><strong>{headset.name || headset.serial}</strong><span>{view.text}</span>
    </span>
  );
}

export function LocateCallButton({ commands, disabled, zh }: {
  commands: ReturnType<typeof useRobotCommands>;
  disabled: boolean;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const { calling } = commands;
  return (
    <button
      type="button" className={`station-tile-action is-call${calling ? " is-active" : ""}`}
      aria-pressed={calling} disabled={commands.callPending || disabled}
      title={calling
        ? t("停止呼叫定位，恢复正常灯色", "Stop locate call")
        : t("呼叫机器人：亮红灯并每 10 秒喊一次它的位置，如“四排一号”", "Locate robot: red lamp, and its place said every 10 s")}
      onClick={() => void commands.toggleCall()}
    >
      {calling ? t("呼叫中", "Calling") : t("呼叫", "Call")}
    </button>
  );
}

function RestartNote({ restart, now, zh }: { restart: StationRestart; now: number; zh: boolean }) {
  const { request, outstanding, observation } = restart;
  if (request) {
    const view = restartProgressText(request, zh, observation, now);
    return (
      <DockNote className={`station-tile-restart is-${request.phase}`} alert={request.phase === "failed"} title={view.title}>
        {view.text}
      </DockNote>
    );
  }
  if (!outstanding) return null;
  const view = outstandingRestartText(outstanding, zh);
  return <DockNote className={`station-tile-restart is-${outstanding.phase}`} title={view.title}>{view.text}</DockNote>;
}

export function TileStatusGroup({ zh, children }: { zh: boolean; children: ReactNode }) {
  return (
    <div className="station-tile-dock-status" role="group" aria-label={bilingual(zh)("运行状态", "Run state")}>
      {children}
    </div>
  );
}

// What the robot is in, what it was asked to be in, and how far each request sent from here has come.
// In compact mode (used by the redesigned admin card), power/clock pills live in line 2 so this strip stays empty
// unless a live receipt, VR alert, calling badge, restart, or rejoin state needs attention.
export function StationTileStatus({ card, tile, robot, restart, rejoin, now, compact = false }: {
  card: TileCard;
  tile: StationTileState;
  robot: TileCommands;
  restart?: StationRestart;
  rejoin?: RobotRejoinObservation;
  now: number;
  compact?: boolean;
}) {
  const { node, power, zh } = card;
  const { commands, poseRobot, desiredPose } = robot;
  const powerRequest = power.request;
  // A request whose window closed goes once the robot reaches the state after all.
  const reachedLate = powerRequest?.phase === "unconfirmed" && tile.power === powerRequest.desired;
  const requestView = powerRequest && !reachedLate ? powerRequestText(powerRequest, zh) : undefined;
  const vr = node.metadata.annotations?.["rlark.io/vr"];
  const hasDynamic =
    Boolean(desiredPose && !desiredPose.home) ||
    Boolean(commands.calling) ||
    Boolean(rejoin) ||
    Boolean(restart && (restart.request || restart.outstanding)) ||
    Boolean(powerRequest && requestView) ||
    Boolean(commands.receipt);

  if (compact && !hasDynamic && !vr) return null;

  return (
    <TileStatusGroup zh={zh}>
      {!compact && <PowerPills tile={tile} zh={zh} />}
      <HeadsetPill report={vr} zh={zh} />
      {!compact && !tile.held && <RobotPoseStatus robot={poseRobot} zh={zh} />}
      {desiredPose && !desiredPose.home && (
        <DockNote className="station-tile-desired-pose" title={desiredPose.text}>{desiredPose.text}</DockNote>
      )}
      {(!compact || commands.calling) && <LocateCallButton commands={commands} disabled={!tile.online} zh={zh} />}
      {rejoin && (
        <DockNote className={`station-tile-rejoin-status is-${rejoin.phase}`} alert={rejoin.alert} title={rejoin.title}>
          {rejoin.text}
        </DockNote>
      )}
      {restart && <RestartNote restart={restart} now={now} zh={zh} />}
      {powerRequest && requestView && (
        <DockNote
          className={`station-tile-request is-${powerRequest.phase}`}
          alert={powerRequest.phase === "failed"} title={requestView.title}
        >
          {requestView.text}
        </DockNote>
      )}
      {commands.receipt && (
        <DockNote className={`station-tile-request${commands.failed ? " is-failed" : ""}`} alert={commands.failed}>
          {commands.receipt}
        </DockNote>
      )}
    </TileStatusGroup>
  );
}

import type { ReactNode } from "react";
import type { RobotPowerRequest } from "../components/useRobotPower";
import type { useRobotCommands } from "../components/useRobotCommands";
import { RobotPoseStatus } from "../components/RobotControls";
import { bilingual } from "../i18n";
import type { ControlledRobot } from "../lib/controlledRobot";
import { outstandingRestartText, restartProgressText } from "../lib/nodeRestart";
import type { DesiredPoseView } from "../lib/robotPose";
import {
  robotPowerActionTiming, robotPowerActionWait, robotPowerShortLabel,
} from "../lib/robotPower.js";
import type { RobotRejoinObservation } from "../lib/robotRejoinTask";
import { headsetState, parseRobotVR } from "../lib/robotVR";
import type { StationTileState } from "../lib/stationTile";
import type { StationRestart } from "./StationTileActions";

const desiredPowerLabels: Record<StationTileState["desired"], readonly [string, string]> = {
  ready: ["运行", "Run"],
  powered: ["已上电", "Powered"],
  off: ["下电", "Off"],
};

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
        text: [t("已受理", "Accepted"), request.waiting || robotPowerActionTiming(request.action, zh)].filter(Boolean).join(" · "),
        title: [
          t("Gateway 已受理，机器人还没上报到目标状态", "Accepted by the Gateway; the robot has not reported the target state yet"),
          robotPowerActionWait(request.action, zh),
          waiting,
        ].filter(Boolean).join(" · "),
      };
    case "observed":
      return { text: t("已生效", "Applied"), title: t("机器人已上报目标状态", "The robot reports the target state") };
    case "unconfirmed":
      return {
        text: t("已受理，未观测到", "Accepted, not observed"),
        title: [
          t("限时内没有观测到目标状态", "The target state was not observed in time"),
          waiting || t("原因见节点注解 rlark.io/power 的 waiting", "See the Node annotation rlark.io/power (waiting)"),
        ].join(" · "),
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

function PowerPills({ tile, zh }: { tile: StationTileState; zh: boolean }) {
  const t = bilingual(zh);
  const { power: powerNow, offline } = tile;
  const alert = powerNow === "fault" || powerNow === "estop";
  const tone = offline ? "offline" : alert ? "alert" : powerNow || "none";
  const actual = offline
    ? t("离线", "Offline")
    : powerNow ? robotPowerShortLabel(powerNow, zh) : t("未上报", "No report");
  const muted = offline || !powerNow || powerNow === "off" || powerNow === "unknown";
  return (
    <>
      <span className="station-tile-pill is-desired">
        <small>{t("期望", "Desired")}</small>
        <strong>{t(...desiredPowerLabels[tile.desired])}</strong>
      </span>
      <span className={`station-tile-pill is-actual is-${tone}`}>
        <small>{t("实际", "Actual")}</small>
        <strong className={muted ? "is-muted" : ""}>{actual}</strong>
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

function LocateCallButton({ commands, disabled, zh }: {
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
        : t("呼叫机器人：亮红灯并每 10 秒播报本机编号", "Locate robot: red lamp and voice alert every 10 s")}
      onClick={() => void commands.toggleCall()}
    >
      {calling ? t("呼叫中", "Calling") : t("呼叫", "Call")}
    </button>
  );
}

function RestartNote({ restart, now, zh }: { restart: StationRestart; now?: number; zh: boolean }) {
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

// What the robot is in, what it was asked to be in, and how far each request sent from here has come.
export function StationTileStatus({
  tile, poseRobot, annotations, desiredPose, commands, rejoin, restart, powerRequest, admin, now, zh,
}: {
  tile: StationTileState;
  poseRobot: ControlledRobot;
  annotations?: Record<string, string>;
  desiredPose?: DesiredPoseView;
  commands: ReturnType<typeof useRobotCommands>;
  rejoin?: RobotRejoinObservation;
  restart?: StationRestart;
  powerRequest?: RobotPowerRequest;
  admin: boolean;
  now?: number;
  zh: boolean;
}) {
  const t = bilingual(zh);
  // A request whose window closed goes once the robot reaches the state after all.
  const reachedLate = powerRequest?.phase === "unconfirmed" && tile.power === powerRequest.desired;
  const requestView = powerRequest && !reachedLate ? powerRequestText(powerRequest, zh) : undefined;
  return (
    <div className="station-tile-dock-status" role="group" aria-label={t("运行状态", "Run state")}>
      <PowerPills tile={tile} zh={zh} />
      <HeadsetPill report={annotations?.["rlark.io/vr"]} zh={zh} />
      {admin && !tile.held && <RobotPoseStatus robot={poseRobot} zh={zh} />}
      {desiredPose && !desiredPose.home && (
        <DockNote className="station-tile-desired-pose" title={desiredPose.text}>{desiredPose.text}</DockNote>
      )}
      {admin && <LocateCallButton commands={commands} disabled={!tile.online} zh={zh} />}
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
    </div>
  );
}

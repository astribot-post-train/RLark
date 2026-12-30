import { useEffect, useId, useRef, useState } from "react";
import { ChevronDown, ExternalLink } from "lucide-react";
import { RobotPoseButton } from "../components/RobotControls";
import { RobotRollCall } from "../components/RobotRollCall";
import type { useRobotCommands } from "../components/useRobotCommands";
import { bilingual } from "../i18n";
import { restartBlockedReason, restartUnfinished, type StationRestart } from "../lib/nodeRestart";
import type { DesiredPoseView } from "../lib/robotPose";
import { tilePlaceholder, type StationTileState } from "../lib/stationTile";
import { StationTileActions } from "./StationTileActions";
import type { TileCard, TileCommands } from "./stationTileCard";
import type { StationRecheck, StationRejoinControl } from "./StationTileRecovery";
import { LocateCallButton } from "./StationTileStatus";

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

// Secondary per-robot controls folded into a clean "更多操作 ▾" popover menu so the card stays single-row while
// keeping every existing knob (power, driver, 期望回位, 回位, 点名, 呼叫, 整机重启, 重新检测, 重新接入, 厂商页面) reachable.
export function AdminTileActions({ card, tile, robot, restart, recheck, rejoin, vendorPage }: {
  card: TileCard;
  tile: StationTileState;
  robot: TileCommands;
  restart?: StationRestart;
  recheck?: StationRecheck;
  rejoin?: StationRejoinControl;
  vendorPage?: string;
}) {
  const { station, labels, power, zh } = card;
  const { commands, poseRobot, desiredPose } = robot;
  const t = bilingual(zh);
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);
  const menuID = useId();

  useEffect(() => {
    if (!open) return;
    const onMouseDown = (event: MouseEvent) => {
      if (!wrapRef.current?.contains(event.target as Node)) setOpen(false);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", onMouseDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onMouseDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const restartBlocked = restart ? restartBlockedReason(restart, zh) : "";
  const restarting = restart !== undefined && (restart.pending || restartUnfinished(restart));
  const driverBlocked = tile.power !== "ready" ? t("驱动未就绪", "Driver not ready") : "";
  const recoverable = tile.offline && tile.phase !== "Retired";

  return (
    <div ref={wrapRef} className="station-tile-more-wrap">
      <button
        type="button"
        className="station-tile-more-btn"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={menuID}
        onClick={() => setOpen((value) => !value)}
      >
        <span>{t("更多操作", "More")}</span>
        <ChevronDown size={13} aria-hidden="true" />
      </button>
      {open && (
        <div
          id={menuID}
          className="station-tile-more-menu"
          role="menu"
          aria-label={t("更多操作", "More actions")}
        >
          <StationTileActions card={card} tile={tile} powerDisabled={restarting}>
            <div className="station-tile-action-group is-pose" role="group" aria-label={t("回位", "Home")}>
              <DesiredHomeButton commands={commands} desiredPose={desiredPose} disabled={!tile.online} zh={zh} />
              <RobotPoseButton robots={[poseRobot]} zh={zh} />
              <LocateCallButton commands={commands} disabled={!tile.online} zh={zh} />
              <RobotRollCall
                key={station.spec.nodeUID} node={poseRobot.node} namespace={poseRobot.namespace}
                uid={station.spec.nodeUID} number={labels?.["rlark.io/robot-id"]} powerNote={poseRobot.powerNote} zh={zh}
                blocked={tilePlaceholder(tile, zh) || restartBlocked || driverBlocked}
              />
            </div>
            {(restart?.available || recheck || (recoverable && rejoin) || vendorPage) && (
              <div className="station-tile-more-extra">
                {restart?.available && (
                  <RestartAction restart={restart} blocked={restartBlocked} powerPending={power.pending} zh={zh} />
                )}
                {recheck && (
                  <button
                    type="button"
                    className="station-tile-action"
                    disabled={recheck.pending}
                    onClick={() => {
                      recheck.run();
                      setOpen(false);
                    }}
                  >
                    {recheck.pending ? t("检测中…", "Checking…") : t("重新检测", "Re-check")}
                  </button>
                )}
                {recoverable && rejoin && (
                  <button
                    type="button"
                    className="station-tile-action"
                    disabled={Boolean(recheck?.pending) || rejoin.pending}
                    onClick={() => {
                      rejoin.press();
                      setOpen(false);
                    }}
                  >
                    {rejoin.pending ? t("评估中…", "Checking…") : t("重新接入", "Rejoin")}
                  </button>
                )}
                {vendorPage && (
                  <a
                    className="station-tile-action station-tile-vendor"
                    href={vendorPage}
                    target="_blank"
                    rel="noreferrer"
                  >
                    {t("厂商页面", "Vendor page")}
                    <ExternalLink size={11} aria-hidden="true" />
                  </a>
                )}
              </div>
            )}
          </StationTileActions>
        </div>
      )}
    </div>
  );
}

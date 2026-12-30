import { useCallback, useSyncExternalStore, type RefObject } from "react";
import type { StationItem } from "../api";
import { NodeName } from "../components/NodeName";
import { RobotHolderSwitch } from "../components/RobotHolderSwitch";
import { RobotStopButton } from "../components/RobotControls";
import { useRobotCommands } from "../components/useRobotCommands";
import { bilingual } from "../i18n";
import { cameraCells, publishedCameras, type CamerasReport } from "../lib/cameras";
import { clockTone, formatClockOffset, readNodeClock } from "../lib/clockSync";
import { readRejoinObservation, subscribeRejoinObservation } from "../lib/rejoinObservations";
import { robotMaintenanceLabel, robotMaintenanceState, robotSelfCheckFailures, robotSelfCheckState } from "../lib/robotHealth";
import { robotPlace } from "../lib/robotPlace";
import { desiredPoseView } from "../lib/robotPose";
import { robotPowerCodes } from "../lib/robotPowerNote";
import type { RobotRejoinObservation } from "../lib/robotRejoinTask";
import { offlineCell } from "../lib/stationCameras";
import { stationRecoveryHint } from "../lib/stationDisplay";
import { stationCardNameID } from "../lib/stationElementIDs";
import { actualPowerPill, stationTileState, tilePlaceholder, type StationTileState } from "../lib/stationTile";
import { vendorCodesLabel } from "../lib/vendorCodes";
import { vendorPageURL } from "../lib/vendorPage";
import { AdminTileActions } from "./AdminTileActions";
import { StationExpander } from "./StationExpander";
import { StationTile } from "./StationTile";
import type { StationAdmin, TileCard, TileCommands } from "./stationTileCard";
import { StationTileRecovery, type StationRejoinControl } from "./StationTileRecovery";
import { StationTileStatus } from "./StationTileStatus";

// What a rejoin under way last published for the card; until then, what the page read.
function useRejoinObservation({ liveKey, task }: StationRejoinControl) {
  const subscribe = useCallback(
    (listener: () => void) => subscribeRejoinObservation(liveKey, listener),
    [liveKey],
  );
  const read = useCallback(() => readRejoinObservation(liveKey), [liveKey]);
  return useSyncExternalStore(subscribe, read, () => undefined) ?? task;
}

function stationIP(card: TileCard, admin: StationAdmin): string {
  const tunnel = card.station.status?.tunnelAddress?.split("/")[0];
  if (tunnel) return tunnel;
  const admitted = admin.admission?.tunnel_address?.split("/")[0];
  if (admitted) return admitted;
  const addresses = card.node.status?.addresses ?? [];
  return (addresses.find((item) => item.type === "InternalIP") ?? addresses[0])?.address ?? "";
}

function cameraFaultLabel(report: CamerasReport | undefined, zh: boolean): string {
  const t = bilingual(zh);
  if (!report || report.state === "ok") return "";
  if (report.state === "stuck") return t("相机卡死", "Camera stuck");
  if (report.state === "degraded") return t("相机降级", "Camera degraded");
  if (report.state === "recovering") return t("相机恢复中", "Camera recovering");
  return "";
}

function cornerStatus(
  tile: StationTileState,
  card: TileCard,
  admin: StationAdmin,
  report: CamerasReport | undefined,
): { text: string; tone: "alert" | "warn" | "muted" } | undefined {
  const t = bilingual(card.zh);
  const { labels } = card;
  const annotations = card.node.metadata.annotations;
  if (tile.held) return { text: t("厂商托管", "Vendor"), tone: "muted" };
  if (tile.phase === "Conflict") return { text: t("冲突", "Conflict"), tone: "alert" };
  if (tile.phase === "Retired") return { text: t("已移除", "Retired"), tone: "muted" };
  if (tile.offline) return { text: t("离线", "Offline"), tone: "muted" };
  if (tile.power === "estop") return { text: t("急停", "E-stop"), tone: "alert" };
  if (tile.power === "fault") return { text: t("硬件报错", "Fault"), tone: "alert" };
  if (robotSelfCheckState(labels) === "failed") return { text: t("自检失败", "Self-check failed"), tone: "alert" };
  if (admin.siteNode?.identity_verified === "False") return { text: t("身份不匹配", "ID mismatch"), tone: "alert" };
  const camBadge = cameraFaultLabel(report, card.zh);
  if (camBadge) return { text: camBadge, tone: report?.state === "stuck" ? "alert" : "warn" };
  if (robotMaintenanceState(labels)) return { text: t("维护中", "Maintenance"), tone: "warn" };
  if (annotations?.["rlark.io/robot-claim"]) return undefined;
  return undefined;
}

function faultReason(
  tile: StationTileState,
  card: TileCard,
  admin: StationAdmin,
  report: CamerasReport | undefined,
): string {
  const t = bilingual(card.zh);
  if (tile.offline || tile.held) return "";
  const annotations = card.node.metadata.annotations;
  if (tile.power === "estop") return t("急停已按下", "Emergency stop");
  if (tile.power === "fault") {
    const codes = robotPowerCodes(annotations?.["rlark.io/power"]);
    return codes ? `${t("驱动错误", "Driver error")}: ${vendorCodesLabel(codes, card.zh)}` : t("硬件报错", "Hardware fault");
  }
  if (robotSelfCheckState(card.labels) === "failed") {
    const failures = robotSelfCheckFailures(annotations?.["rlark.io/self-check"]);
    return failures.length ? `${t("自检", "Check")}: ${failures.join(t("、", ", "))}` : t("自检失败", "Self-check failed");
  }
  const cam = cameraFaultLabel(report, card.zh);
  if (cam) return cam;
  if (admin.siteNode?.identity_verified === "False") return t("身份不匹配", "Identity mismatch");
  const maintenance = robotMaintenanceState(card.labels);
  if (maintenance) return robotMaintenanceLabel(maintenance, card.zh);
  return "";
}

function lampTone(tile: StationTileState, badgeTone?: "alert" | "warn" | "muted"): string {
  if (tile.offline || tile.held || tile.phase === "Retired") return "muted";
  if (badgeTone === "alert" || tile.power === "fault" || tile.power === "estop") return "alert";
  if (badgeTone === "warn") return "warn";
  if (tile.claimed) return "claim";
  if (tile.power === "ready") return "ok";
  if (tile.power === "powered") return "warn";
  return "muted";
}

function PreviewBadges({
  card,
  tile,
  badge,
  place,
  measuredFps,
}: {
  card: TileCard;
  tile: StationTileState;
  badge?: { text: string; tone: "alert" | "warn" | "muted" };
  place: string;
  measuredFps: RefObject<HTMLSpanElement | null>;
}) {
  const t = bilingual(card.zh);
  const modeLabel = tile.held
    ? t("厂商", "Vendor")
    : tile.offline
      ? t("离线", "Offline")
      : card.liveEnabled
        ? "4×LIVE"
        : t("静态图", "Still");
  const pillText = place ? `${modeLabel} · ${place}` : modeLabel;
  return (
    <div className="station-tile-corner-overlay">
      {badge && (
        <span className={`station-tile-corner-badge is-${badge.tone}`}>
          {badge.text}
        </span>
      )}
      <span className={`station-tile-live-pill${tile.online && card.liveEnabled ? " is-live" : ""}`}>
        {tile.online && card.liveEnabled && <i aria-hidden="true" />}
        <span>{pillText}</span>
        <small ref={measuredFps} className="station-tile-measured-fps" />
      </span>
    </div>
  );
}

// Compact 2-line info dock + single-row bottom action bar matching prototype 03.
function AdminDock({
  card,
  admin,
  tile,
  report,
  place,
  badgeTone,
  observedRejoin,
}: {
  card: TileCard;
  admin: StationAdmin;
  tile: StationTileState;
  report?: CamerasReport;
  place: string;
  badgeTone?: "alert" | "warn" | "muted";
  observedRejoin?: RobotRejoinObservation;
}) {
  const { station, node, labels, zh, chosen, expanded, onChoose, onToggle } = card;
  const { restart, powerNote, now, recheck, rejoin } = admin;
  const { name, namespace } = station.metadata;
  const { annotations } = node.metadata;
  const t = bilingual(zh);
  const reached = !tilePlaceholder(tile, zh);
  const robot: TileCommands = {
    commands: useRobotCommands(station, labels, annotations, zh),
    poseRobot: { key: `${namespace}/${name}`, node: name, namespace, labels: reached ? labels : {}, powerNote },
    desiredPose: desiredPoseView(labels, annotations?.["rlark.io/power"], zh),
  };
  const robotNode = { ...node, metadata: { ...node.metadata, namespace, labels } };
  const ip = stationIP(card, admin);
  const clock = readNodeClock({ labels, annotations });
  const clockLevel = clockTone(clock);
  const clockText = clock ? formatClockOffset(clock.offset_ms, { compact: true }) : "";
  const power = actualPowerPill(tile, zh);
  const claim = labels?.["rlark.io/robot-claim"];
  const reason = faultReason(tile, card, admin, report);
  const vendorPage = vendorPageURL(robotNode);

  return (
    <div className="station-tile-info-dock">
      <div className="station-tile-line1">
        <input
          type="checkbox"
          className="station-card-check"
          aria-label={t(`选中 ${name}`, `Select ${name}`)}
          checked={chosen}
          onChange={(event) => onChoose(event.target.checked)}
        />
        <span className={`station-tile-lamp is-${lampTone(tile, badgeTone)}`} aria-hidden="true" />
        <h3 id={stationCardNameID(station)} className="station-tile-identity">
          {place && <strong className="station-tile-place">{place}</strong>}
          <span className={place ? "station-tile-slug" : "station-tile-place"}>
            <NodeName node={node} />
          </span>
        </h3>
        {ip && <code className="station-tile-ip">{ip}</code>}
      </div>

      <div className="station-tile-line2">
        {tile.claimed && (
          <span className="station-tile-chip is-claim" title={claim || t("Run 使用中", "In use by Run")}>
            {t("Run 使用中", "In use")}
          </span>
        )}
        {tile.held ? (
          <span className="station-tile-chip is-vendor">
            {t("已归还厂商", "Held by vendor")}
          </span>
        ) : (
          <span className={`station-tile-chip is-power is-${power.tone}`}>
            {power.text}
          </span>
        )}
        {clockText && (
          <span
            className={`station-tile-chip is-clock is-${clockLevel}`}
            title={clock?.round_trip_ms !== undefined ? `${t("往返", "RTT")} ${clock.round_trip_ms.toFixed(2)} ms` : undefined}
          >
            {t("时钟", "Clock")} {clockText}
          </span>
        )}
        {reason && <span className="station-tile-fault" title={reason}>{reason}</span>}
      </div>

      <StationTileStatus
        card={card}
        tile={tile}
        robot={robot}
        restart={restart}
        rejoin={observedRejoin}
        now={now}
        compact
      />

      <div className="station-tile-bar">
        <div className="station-tile-bar-left">
          <RobotHolderSwitch node={robotNode} machine={admin.holderMachine} zh={zh} />
        </div>
        <div className="station-tile-bar-right">
          {!tile.held && <RobotStopButton robots={[robot.poseRobot]} zh={zh} />}
          <StationExpander
            station={station}
            expanded={expanded}
            className="station-tile-expand"
            iconSize={13}
            label={expanded ? t("收起详情", "Collapse details") : t("展开详情", "Expand details")}
            onToggle={onToggle}
          >
            <span className="station-tile-expand-label">{expanded ? t("收起", "Hide") : t("详情", "Details")}</span>
          </StationExpander>
          <AdminTileActions
            card={card}
            tile={tile}
            robot={robot}
            restart={restart}
            recheck={recheck}
            rejoin={rejoin}
            vendorPage={vendorPage}
          />
        </div>
      </div>
    </div>
  );
}

// Recovery line only when offline or when a rejoin task has something to report.
function AdminFooter({ station, admin, tile, observedRejoin, zh }: {
  station: StationItem;
  admin: StationAdmin;
  tile: StationTileState;
  observedRejoin?: RobotRejoinObservation;
  zh: boolean;
}) {
  const { now, recheck, rejoin } = admin;
  const recoverable = tile.offline && tile.phase !== "Retired";
  const hint = recoverable ? stationRecoveryHint(station, now, zh) : "";
  if (!hint && !rejoin.notice && !observedRejoin) return null;
  return (
    <StationTileRecovery hint={hint} recheck={recheck} rejoin={rejoin} observed={observedRejoin} zh={zh} />
  );
}

export function AdminStationTile({ card, admin }: { card: TileCard; admin: StationAdmin }) {
  const { station, labels, zh } = card;
  const tile = stationTileState(station, labels);
  const observedRejoin = useRejoinObservation(admin.rejoin);
  const report = publishedCameras(admin.cameraReport);
  const cells = cameraCells(report, zh, admin.siteDataState !== "unavailable");
  const place = robotPlace(labels);
  const badge = cornerStatus(tile, card, admin, report);
  return (
    <StationTile
      card={card}
      tile={tile}
      report={report}
      cells={tile.offline ? cells.map((cell) => offlineCell(cell, zh)) : cells}
      overlay={{ siteNode: admin.siteNode, admission: admin.admission }}
      className="is-admin-card"
      preview={(_camera, measuredFps) => (
        <PreviewBadges card={card} tile={tile} badge={badge} place={place} measuredFps={measuredFps} />
      )}
      dock={
        <AdminDock
          card={card}
          admin={admin}
          tile={tile}
          report={report}
          place={place}
          badgeTone={badge?.tone}
          observedRejoin={observedRejoin}
        />
      }
      footer={<AdminFooter station={station} admin={admin} tile={tile} observedRejoin={observedRejoin} zh={zh} />}
    />
  );
}

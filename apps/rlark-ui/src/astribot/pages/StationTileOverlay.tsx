import type { ReactNode, RefObject } from "react";
import { ExternalLink } from "lucide-react";
import { NodeName } from "../components/NodeName";
import { bilingual } from "../i18n";
import {
  robotMaintenanceLabel, robotMaintenanceState,
  robotSelfCheckFailures, robotSelfCheckLabel, robotSelfCheckState,
} from "../lib/robotPower.js";
import { robotRepair, robotRepairTag } from "../lib/robotRepair";
import type { RobotVersions } from "../lib/robotVersions";
import {
  admissionStateClass, admissionStateLabel, machineModel, type NodeAdmission, type SiteNode,
} from "../lib/siteNodeDisplay";
import { shortUID, stationNetworkState, stationPhaseLabel, stationStatusClass } from "../lib/stationDisplay";
import { stationCardNameID } from "../lib/stationElementIDs";
import type { StationTileState } from "../lib/stationTile";
import { StationExpander } from "./StationExpander";
import { NetworkBadge } from "./StationFields";
import type { TileCard } from "./stationTileCard";

// What a page adds to the overlay beyond the robot itself.
export interface TileOverlayFacts {
  siteNode?: SiteNode;
  admission?: NodeAdmission;
  vendorPage?: string;
  holderSwitch?: ReactNode;
  chooseDisabled?: boolean;
}

// What the wall says of its main camera. Both elements are written to directly as frames arrive, without a render.
interface MainCamera {
  metrics: RefObject<HTMLSpanElement | null>;
  measuredFps: RefObject<HTMLSpanElement | null>;
  version?: string;
}

// The identity line and the tags over the top of a robot's main picture.
export function StationTileOverlay({ card, tile, facts, versions, camera }: {
  card: TileCard;
  tile: StationTileState;
  facts: TileOverlayFacts;
  versions: RobotVersions;
  camera: MainCamera;
}) {
  const { station, node, zh, chosen, expanded, onChoose } = card;
  const t = bilingual(zh);
  const { name } = station.metadata;
  return (
    <div className="station-tile-overlay is-top">
      <div className="station-tile-top">
        <input
          type="checkbox" className="station-card-check" aria-label={t(`选中 ${name}`, `Select ${name}`)}
          checked={chosen} disabled={facts.chooseDisabled}
          onChange={(event) => onChoose(event.target.checked)}
        />
        <div className="station-tile-name">
          <div className="station-tile-title">
            <h3 id={stationCardNameID(station)}><NodeName node={node} /></h3>
            <small
              ref={camera.metrics} className="station-tile-camera-metrics"
              title={t(
                "主相机名称、帧龄与取图耗时。帧龄取自相机服务上报或采集时间戳对时，取图耗时由浏览器测量。",
                "Main camera name, frame age and fetch time. Frame age comes from the camera service or its capture stamp; fetch time is measured in the browser.",
              )}
            />
            {camera.version && <small className="station-tile-camera-metrics">{camera.version}</small>}
          </div>
          <TileModelLine card={card} siteNode={facts.siteNode} />
          {facts.holderSwitch}
        </div>
        <small ref={camera.measuredFps} className="station-tile-measured-fps" />
        <span className={`station-tile-phase status ${stationStatusClass(tile.phase)}`}>
          <i />{stationPhaseLabel(tile.phase, zh)}
        </span>
        <StationExpander
          station={station} expanded={expanded} className="station-tile-expand" iconSize={13}
          label={expanded ? t("收起详情", "Collapse details") : t("展开详情", "Expand details")}
          onToggle={card.onToggle}
        >
          <span className="station-tile-expand-label">{expanded ? t("收起", "Hide") : t("详情", "Details")}</span>
        </StationExpander>
      </div>
      <TileTags card={card} tile={tile} facts={facts} versions={versions} />
    </div>
  );
}

function TileModelLine({ card, siteNode }: { card: TileCard; siteNode?: SiteNode }) {
  const { station, labels, zh } = card;
  const t = bilingual(zh);
  return (
    <small>
      {machineModel(labels) || siteNode?.declared_type || siteNode?.observed_type || "—"} ·{" "}
      <code className="inline-code">UID {shortUID(station.spec.nodeUID)}</code>
      {siteNode?.clock && (
        <>
          {" · "}
          <span
            className={`station-tile-rtt${siteNode.clock.round_trip_ms > 10 ? " is-slow" : ""}`}
            title={t(
              "管理机经隧道到这台机器人的往返耗时（对时测量，约 30 s 一次）。超过 10 ms 说明链路排队，时钟只测得准到它的一半。",
              "Round trip from the management plane to this robot through its tunnel (the clock measurement, about every 30 s). Over 10 ms the link is queued, and the clock is known only to half of it.",
            )}
          >
            {t("往返", "RTT")}{" "}
            {siteNode.clock.round_trip_ms < 10
              ? siteNode.clock.round_trip_ms.toFixed(1)
              : Math.round(siteNode.clock.round_trip_ms)} ms
          </span>
        </>
      )}
    </small>
  );
}

function Tag({ tone, title, children }: { tone?: string; title?: string; children: ReactNode }) {
  return <span className={`station-tile-tag${tone ? ` is-${tone}` : ""}`} title={title}>{children}</span>;
}

const selfCheckTones: Record<string, string> = { failed: "alert", pending: "warning" };

function VersionTags({ versions, tone, zh }: { versions: RobotVersions; tone?: string; zh: boolean }) {
  const t = bilingual(zh);
  const driverVersions = [
    versions.driver && `${t("整机驱动", "Driver")} ${versions.driver}`,
    versions.cameraDriver && `${t("相机驱动", "Camera driver")} ${versions.cameraDriver}`,
  ].filter(Boolean).join(" · ");
  return (
    <>
      {driverVersions && (
        <Tag
          tone={tone}
          title={t(
            "厂商在机器人上的记录：x86 的整机驱动（发布标签和提交）、Orin 的相机驱动（提交）",
            "The vendor's records on the robot: the robot's driver on the x86 (release tag and commit), the cameras' driver on the Orin (commit)",
          )}
        >
          {driverVersions}
        </Tag>
      )}
      {versions.images && (
        <Tag
          tone={tone}
          title={t(
            "这台机器人的 Pod 在跑的镜像（摘要前 8 位）：RLark 的 s1u-robot 和应用的设备层",
            "The images this robot's Pod runs (first 8 digest digits): RLark's s1u-robot and the application's device layer",
          )}
        >
          {versions.images}
        </Tag>
      )}
    </>
  );
}

function TileTags({ card, tile, facts, versions }: {
  card: TileCard;
  tile: StationTileState;
  facts: TileOverlayFacts;
  versions: RobotVersions;
}) {
  const { station, labels, zh } = card;
  const { annotations } = card.node.metadata;
  const { siteNode, admission, vendorPage } = facts;
  const t = bilingual(zh);
  const selfCheck = robotSelfCheckState(labels);
  const failures = selfCheck === "failed"
    ? robotSelfCheckFailures(annotations?.["rlark.io/self-check"]).join(t("、", ", "))
    : "";
  const maintenance = robotMaintenanceState(labels);
  const repairTag = robotRepairTag(robotRepair(annotations?.["rlark.io/repair"]), zh);
  const lastReport = tile.offline ? "muted" : undefined;
  return (
    <div className="station-tile-tags">
      {admission && (
        <Tag tone={admissionStateClass(admission.state)} title={admission.reason}>
          {admissionStateLabel(admission.state, zh)}
        </Tag>
      )}
      {selfCheck && (
        <Tag tone={lastReport ?? selfCheckTones[selfCheck] ?? "good"} title={failures || undefined}>
          {t("自检", "Self-check ")}{robotSelfCheckLabel(selfCheck, zh)}
          {failures && `${t("：", ": ")}${failures}`}
        </Tag>
      )}
      {maintenance && (
        <Tag tone="warning" title={robotMaintenanceLabel(maintenance, zh)}>{t("维护中", "Maintenance")}</Tag>
      )}
      {repairTag && <Tag tone={repairTag.tone} title={repairTag.title}>{repairTag.text}</Tag>}
      {siteNode?.identity_verified === "False" && (
        <Tag tone="alert" title={siteNode.identity_reason}>{t("身份不匹配", "identity mismatch")}</Tag>
      )}
      <NetworkBadge state={stationNetworkState(station)} zh={zh} />
      <VersionTags versions={versions} tone={lastReport} zh={zh} />
      {vendorPage && (
        <a className="station-tile-tag station-tile-vendor" href={vendorPage} target="_blank" rel="noreferrer">
          {t("厂商页面", "Vendor page")}<ExternalLink size={11} aria-hidden="true" />
        </a>
      )}
    </div>
  );
}

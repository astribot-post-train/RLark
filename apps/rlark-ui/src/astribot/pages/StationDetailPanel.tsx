import { useState } from "react";
import { ChevronDown, Fingerprint } from "lucide-react";
import { formatChinaDateTime } from "../../utils/time.js";
import type { StationItem } from "../api";
import { ErrorNotice } from "../components/ErrorNotice";
import { NodeLinks } from "../components/NodeLinks";
import { StatusPill } from "../components/StatusPill";
import { bilingual } from "../i18n";
import { CAMERA_VIEWS, cameraViewNames, publishedCameras } from "../lib/cameras";
import {
  clockStateLabel,
  clockTone,
  formatClockMetric,
  formatClockOffset,
  readNodeClock,
} from "../lib/clockSync";
import { nodeSelfLink } from "../lib/nodeSelfLink";
import { parseJSON } from "../lib/parseJSON";
import { robotClaimed, vendorHolds } from "../lib/robotHolder";
import { isRobotNode, robotPowerDesired, robotPowerState } from "../lib/robotPower.js";
import { stationPhase, stationPhaseLabel, stationRecoveryHint, stationStatusClass } from "../lib/stationDisplay";
import { stationDetailsID } from "../lib/stationElementIDs";
import { keyOf } from "../lib/stationKeys";
import { stationHasNodeUIDConflict } from "../lib/stationRecord";
import { RobotCalibrationPanel } from "./RobotCalibrationPanel";
import { RobotPlaceEditor } from "./RobotPlaceEditor";
import { StationBodyStatePanel } from "./StationBodyStatePanel";
import {
  StationConflictBanner,
  StationDetailHeader,
  type StationDetailHeaderProps,
} from "./StationDetailHeader";
import { StationHardware } from "./StationHardware";
import { StationMetadataColumns } from "./StationMetadataColumns";
import { StationRobotSection } from "./StationRobotSection";
import { StationRunningImages } from "./StationRunningImages";
import type { StationView } from "./stationView";

interface StationOverviewProps {
  view: StationView;
  // Why the last read or action of the station failed.
  refreshError: string;
  // False while the camera zoom dialog owns the picture: the wall pauses its loops and resumes on return.
  cameraActive: boolean;
  onPower: (action: import("../lib/robotPower.js").RobotPowerAction, label: string) => void;
  onRefresh: () => void;
}

// Format a container image reference as `name@sha256:12chars` matching prototype 04.
export function shortImageRef(ref?: string): string {
  if (!ref) return "";
  const [namePart, digest] = ref.split("@sha256:");
  const baseName = namePart.split("/").pop() || namePart;
  if (digest) return `${baseName}@sha256:${digest.slice(0, 12)}`;
  return baseName;
}

// What needs attention before anything else: a failed refresh, how to bring the station back, an identity conflict.
function StationNotices({
  view: { item: station, now, zh },
  refreshError,
  onRefresh,
}: Pick<StationOverviewProps, "view" | "refreshError" | "onRefresh">) {
  const t = bilingual(zh);
  const phase = stationPhase(station);
  return (
    <>
      <ErrorNotice
        message={refreshError}
        className="station-detail-alert"
        retry={{ label: t("重试", "Retry"), onRetry: onRefresh }}
      />

      {phase !== "Retired" && phase !== "Bound" && (
        <p className="station-detail-recovery" role="note">
          {stationRecoveryHint(station, now, zh)}
        </p>
      )}

      {phase === "Conflict" && (
        <StationConflictBanner
          recordedUID={station.spec.nodeUID}
          conflictUID={station.status?.observation?.nodeUID}
          zh={zh}
        />
      )}
    </>
  );
}

// Prototype 04 compact key-value summary: SN, cluster, node/holder, power/desired, Run claim, NIC clock, fingerprints, heartbeat.
function StationDrawerIdentity({ view }: { view: StationView }) {
  const { item: station, cluster, node, labels, zh } = view;
  const t = bilingual(zh);
  const phase = stationPhase(station);
  const annotations = node.metadata.annotations ?? {};
  const serial = annotations["rlark.io/body-serial"] || station.status?.observation?.systemUUID || "—";
  const held = vendorHolds(labels);
  const claimed = robotClaimed(labels);
  const claim = labels?.["rlark.io/robot-claim"] || "";
  const powerNow = robotPowerState(labels) || "—";
  const powerDesired = robotPowerDesired(labels) || "—";
  const clock = readNodeClock({ labels, annotations });
  const clockLevel = clockTone(clock);
  const uidShort = station.spec.nodeUID ? station.spec.nodeUID.slice(0, 12) : "—";
  const sysShort = station.status?.observation?.systemUUID?.slice(0, 12) || "";
  const fingerprint = [uidShort, sysShort].filter(Boolean).join(" / ");
  const lastSeen = station.status?.node?.lastSeenTime;

  return (
    <section className="station-drawer-section" aria-label={t("硬件身份与实时状态", "Hardware identity and live state")}>
      <h4>{t("硬件身份与实时状态", "Hardware identity & live state")}</h4>
      <dl className="station-drawer-kv">
        <div>
          <dt>{t("永久序列号", "Serial number")}</dt>
          <dd><code>{serial}</code></dd>
        </div>
        <div>
          <dt>{t("所属集群", "Cluster")}</dt>
          <dd>{cluster?.name ?? t("集群未确定", "Cluster unresolved")}</dd>
        </div>
        <div>
          <dt>{t("节点 / 归属", "Node / holder")}</dt>
          <dd className="station-drawer-pills">
            <StatusPill tone={stationStatusClass(phase)}>{stationPhaseLabel(phase, zh)}</StatusPill>
            <span className={`station-drawer-badge${held ? " is-muted" : " is-brand"}`}>
              {held ? t("厂商托管", "Vendor") : "AstriGuard"}
            </span>
          </dd>
        </div>
        <div>
          <dt>{t("电源 / 期望", "Power / desired")}</dt>
          <dd><code>{powerNow} / {powerDesired}</code></dd>
        </div>
        <div>
          <dt>{t("Run 占用", "Run claim")}</dt>
          <dd>
            {claimed ? (
              <span className="station-drawer-badge is-claim">{claim || t("使用中", "In use")}</span>
            ) : (
              <span className="muted">{t("空闲", "Idle")}</span>
            )}
          </dd>
        </div>
        <div>
          <dt>{t("NIC 时钟伺服", "NIC clock servo")}</dt>
          <dd className="station-drawer-clock">
            {clock ? (
              <>
                <span className={`station-drawer-badge is-clock-${clockLevel}`}>
                  {clockStateLabel(clock.state, zh)}
                </span>
                <code>
                  {formatClockOffset(clock.offset_ms)}
                  {clock.round_trip_ms !== undefined ? ` · RTT ${formatClockMetric(clock.round_trip_ms, "ms")}` : ""}
                  {clock.frequency_ppm !== undefined ? ` · ${formatClockMetric(clock.frequency_ppm, "ppm", 2)}` : ""}
                </code>
              </>
            ) : (
              <span className="muted">{t("未上报", "No report")}</span>
            )}
          </dd>
        </div>
        <div>
          <dt>{t("一致指纹", "Fingerprint")}</dt>
          <dd><code>{fingerprint || "—"}</code></dd>
        </div>
        <div>
          <dt>{t("上次心跳", "Last heartbeat")}</dt>
          <dd><code>{lastSeen ? formatChinaDateTime(lastSeen) : "—"}</code></dd>
        </div>
      </dl>
    </section>
  );
}

// 4-camera real-time FPS 2×2 grid matching prototype 04.
function StationCameraFpsGrid({ view }: { view: StationView }) {
  const { cameraReport, zh } = view;
  const t = bilingual(zh);
  const report = publishedCameras(cameraReport);
  if (!report) return null;
  return (
    <section className="station-drawer-section" aria-label={t("四路相机实测帧率", "4-camera frame rates")}>
      <h4>{t("四路相机实测帧率", "4-camera frame rates")}</h4>
      <div className="station-drawer-fps-grid">
        {CAMERA_VIEWS.map((camView) => {
          const cam = report.cameras[camView];
          const label = t(...cameraViewNames[camView]);
          const tone = !cam
            ? "muted"
            : cam.state === "ok"
              ? "ok"
              : cam.state === "slow"
                ? "warn"
                : "danger";
          const value = !cam
            ? "—"
            : cam.state === "stale" || cam.state === "absent"
              ? t("无画面", "No frames")
              : `${cam.fps.toFixed(1)} fps`;
          return (
            <div key={camView} className={`station-drawer-fps-card is-${tone}`}>
              <span>{label}</span>
              <strong>{value}</strong>
            </div>
          );
        })}
      </div>
    </section>
  );
}

// Dark monospace image digest box (`name@sha256:12chars`) matching prototype 04.
function StationImageDigests({ annotations, zh }: { annotations?: Record<string, string>; zh: boolean }) {
  const t = bilingual(zh);
  const images = parseJSON<{ robot?: string; device?: string }>(annotations?.["rlark.io/images"], {});
  const rows = [
    ["robot", images.robot],
    ["device", images.device],
  ].filter(([, ref]) => Boolean(ref)) as Array<[string, string]>;
  if (!rows.length) return null;
  return (
    <section className="station-drawer-section" aria-label={t("运行镜像摘要", "Running image digests")}>
      <h4>
        {t("运行镜像摘要", "Running image digests")} <code>(rlark.io/images)</code>
      </h4>
      <pre className="station-drawer-images">
        {rows.map(([key, ref]) => `${key}: ${shortImageRef(ref)}`).join("\n")}
      </pre>
    </section>
  );
}

// Closed until asked for: who the machine is, how it joined and what its hubs see of it.
function StationMetadata({ view }: { view: StationView }) {
  const { siteNode, zh } = view;
  return (
    <details className="station-detail-metadata">
      <summary>
        <span>
          <Fingerprint size={15} aria-hidden="true" />
          {bilingual(zh)("身份、网络与条件", "Identity, network and conditions")}
        </span>
        <ChevronDown size={16} aria-hidden="true" />
      </summary>
      <StationMetadataColumns view={view} />
      {siteNode && (
        <NodeLinks
          network={{
            site: {
              online: siteNode.online,
              links: siteNode.network?.links ?? [],
              summary: siteNode.network?.link_summary ?? "",
              self: nodeSelfLink(siteNode.link),
            },
          }}
          zh={zh}
          collapsible
        />
      )}
    </details>
  );
}

function StationOverview({ view, refreshError, cameraActive, onPower, onRefresh }: StationOverviewProps) {
  const { item: station, cluster, labels, node, zh } = view;
  const { name } = station.metadata;
  const retired = stationPhase(station) === "Retired";
  const robot = isRobotNode(labels) && !retired;
  const bodyStateClusterID = cluster?.id ?? station.spec.clusterID;
  return (
    <div className="station-drawer-overview">
      <StationNotices view={view} refreshError={refreshError} onRefresh={onRefresh} />
      <StationDrawerIdentity view={view} />
      {robot && <StationCameraFpsGrid view={view} />}
      {robot && <StationImageDigests annotations={node.metadata.annotations} zh={zh} />}
      {robot && <StationRobotSection view={view} cameraActive={cameraActive} onPower={onPower} />}
      {robot && <RobotPlaceEditor view={view} onSaved={onRefresh} />}
      {robot && <RobotCalibrationPanel view={view} onSaved={onRefresh} />}
      {robot && bodyStateClusterID && (
        <StationBodyStatePanel
          name={name}
          clusterID={bodyStateClusterID}
          uid={station.spec.nodeUID}
          zh={zh}
        />
      )}
      <StationMetadata view={view} />
      {!retired && (
        <StationRunningImages
          name={name}
          clusterID={cluster?.id ?? ""}
          uid={station.spec.nodeUID}
          zh={zh}
        />
      )}
    </div>
  );
}

// A link with ?hardware=<namespace>/<name> opens that station on its hardware tab.
function linkedToHardware(item: StationItem) {
  return new URLSearchParams(window.location.search).get("hardware") === keyOf(item);
}

// The open station inside StationDetailDialog: slide-over drawer matching prototype 04.
export function StationDetailPanel({
  record,
  onDismiss,
  ...overview
}: StationOverviewProps & Pick<StationDetailHeaderProps, "record" | "onDismiss">) {
  const { view, onRefresh } = overview;
  const { item: station, labels, zh } = view;
  const t = bilingual(zh);
  const [monitor, setMonitor] = useState(() => linkedToHardware(station));
  const detailsID = stationDetailsID(station);
  const canMonitor =
    isRobotNode(labels) &&
    stationPhase(station) !== "Retired" &&
    !stationHasNodeUIDConflict(station);
  const monitoring = canMonitor && monitor;
  return (
    <section
      id={detailsID}
      className="station-detail-panel"
      data-monitoring={monitoring}
      aria-labelledby={`${detailsID}-title`}
    >
      <StationDetailHeader view={view} record={record} onRefresh={onRefresh} onDismiss={onDismiss} />
      {canMonitor && (
        <div className="host-tabs">
          <button type="button" aria-pressed={!monitor} onClick={() => setMonitor(false)}>
            {t("概览", "Overview")}
          </button>
          <button type="button" aria-pressed={monitor} onClick={() => setMonitor(true)}>
            {t("硬件监控", "Hardware")}
          </button>
        </div>
      )}
      {monitoring ? (
        <StationHardware key={station.spec.nodeUID} station={station} zh={zh} />
      ) : (
        <StationOverview {...overview} />
      )}
    </section>
  );
}

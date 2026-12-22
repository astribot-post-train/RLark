import { AlertTriangle, Fingerprint, KeyRound, ListFilter, Power } from "lucide-react";
import type { ClusterSummary } from "../../types";
import { formatChinaDateTime } from "../../utils/time.js";
import type { StationItem } from "../api";
import { NodeCameras } from "../components/NodeCameras";
import { RobotPoseButton, RobotPoseStatus, RobotStopButton } from "../components/RobotControls";
import { bilingual } from "../i18n";
import type { cameraCells, CameraView } from "../lib/cameras";
import {
  robotMaintenanceLabel,
  robotMaintenanceState,
  robotPowerDesired,
  robotPowerState,
  robotPowerStateClass,
  robotPowerStateLabel,
  robotSelfCheckLabel,
  robotSelfCheckState,
  type RobotPowerAction,
} from "../lib/robotPower.js";
import { robotRepair, robotRepairStepLabel } from "../lib/robotRepair.js";
import { admissionStateClass, type NodeAdmission, type SiteNode } from "../lib/siteNodeDisplay";
import {
  shortUID,
  stationNetworkState,
  stationPhase,
  stationPhaseLabel,
  stationStatusClass,
} from "../lib/stationDisplay";
import { admissionLabels, type conditionView } from "../lib/stationDrawer";
import { CopyValue, DetailField, NetworkBadge } from "./StationFields";

export interface StationPower {
  press: (action: RobotPowerAction, label: string) => void;
}

function formatClock(seconds: number | null | undefined, zh: boolean): string {
  return seconds
    ? new Date(seconds * 1000).toLocaleTimeString(zh ? "zh-CN" : "en-GB", { hour12: false })
    : "—";
}

export function StationDetailHeader({
  station,
  detailsID,
  titleID,
  deleteReasonID,
  phase,
  controlPlane,
  uidConflict,
  reissueDisabled,
  revokeDisabled,
  deleteDisabled,
  reissueReason,
  revokeReason,
  deleteReason,
  admissionPending,
  deleting,
  zh,
  onRefresh,
  onReissue,
  onRevoke,
  onDelete,
  onDismiss,
}: {
  station: StationItem;
  detailsID: string;
  titleID: string;
  deleteReasonID: string;
  phase: ReturnType<typeof stationPhase>;
  controlPlane: boolean;
  uidConflict: boolean;
  reissueDisabled: boolean;
  revokeDisabled: boolean;
  deleteDisabled: boolean;
  reissueReason: string;
  revokeReason: string;
  deleteReason: string;
  admissionPending: "reissue" | "revoke" | "";
  deleting: boolean;
  zh: boolean;
  onRefresh: () => void;
  onReissue: () => void;
  onRevoke: () => void;
  onDelete: () => void;
  onDismiss: () => void;
}) {
  const t = bilingual(zh);
  const deleteLabel = deleting
    ? t("删除中…", "Deleting…")
    : uidConflict
      ? t("清除旧登记", "Clear stale enrollment")
      : t("删除记录", "Delete record");
  const closeLabel = t("关闭详情", "Close details");
  return (
    <header className="station-detail-head">
      <div className="station-detail-title">
        <span className="station-detail-eyebrow">{t("节点详情", "Node details")}</span>
        <div className="station-detail-name">
          <h3 id={titleID} data-detail-title tabIndex={-1}>
            {station.metadata.name}
          </h3>
          <span className={`status ${stationStatusClass(phase)}`}>
            <i />
            {stationPhaseLabel(phase, zh)}
          </span>
        </div>
        <small className="station-detail-sub">
          {controlPlane && (
            <span className="control-plane-badge">{t("控制面", "Control plane")}</span>
          )}
          <span>UID {shortUID(station.spec.nodeUID)}</span>
        </small>
      </div>
      <div className="station-detail-actions">
        <div
          className="station-detail-action-row"
          role="group"
          aria-label={t("记录操作", "Record actions")}
        >
          <button type="button" className="secondary-button" onClick={onRefresh}>
            {t("重新检测", "Re-check")}
          </button>
          <button
            type="button"
            className="secondary-button"
            disabled={reissueDisabled}
            aria-describedby={reissueReason ? `${detailsID}-reissue-reason` : undefined}
            onClick={onReissue}
          >
            {admissionPending === "reissue"
              ? t("重发中…", "Reissuing…")
              : t("重发入网码", "Reissue code")}
          </button>
          <button
            type="button"
            className="secondary-button"
            disabled={revokeDisabled}
            aria-describedby={revokeReason ? `${detailsID}-revoke-reason` : undefined}
            onClick={onRevoke}
          >
            {admissionPending === "revoke"
              ? t("作废中…", "Revoking…")
              : t("作废入网码", "Revoke code")}
          </button>
          <button
            type="button"
            className="secondary-button danger"
            disabled={deleteDisabled}
            aria-describedby={deleteReason ? deleteReasonID : undefined}
            onClick={onDelete}
          >
            {deleteLabel}
          </button>
          <button
            type="button"
            className="secondary-button station-detail-dismiss"
            onClick={onDismiss}
            aria-label={closeLabel}
            title={closeLabel}
          >
            ×
          </button>
        </div>
        {reissueReason && (
          <small id={`${detailsID}-reissue-reason`} className="station-detail-reason">
            {reissueReason}
          </small>
        )}
        {revokeReason && (
          <small id={`${detailsID}-revoke-reason`} className="station-detail-reason">
            {revokeReason}
          </small>
        )}
        {deleteReason && (
          <small id={deleteReasonID} className="station-detail-reason">
            {deleteReason}
          </small>
        )}
      </div>
    </header>
  );
}

export function StationConflictBanner({
  recordedUID,
  conflictUID,
  zh,
}: {
  recordedUID: string;
  conflictUID?: string;
  zh: boolean;
}) {
  const t = bilingual(zh);
  return (
    <div className="station-detail-conflict" role="note">
      <AlertTriangle size={16} aria-hidden="true" />
      <div>
        <strong>{t("节点 UID 变了", "Node UID changed")}</strong>
        <p>
          {t(
            `这个名字现在上报的节点 UID 是 ${conflictUID ?? "—"}，记录属于 UID ${recordedUID}。此记录不进入隧道网。删除后，仍在上报的节点会按新机器重新登记。`,
            `This name now reports Node UID ${conflictUID ?? "—"} while this record belongs to ${recordedUID}. This record stays out of the tunnel network. If deleted, a node still reporting under this name registers as a new machine.`,
          )}
        </p>
        <dl className="station-detail-conflict-ids">
          <div>
            <dt>{t("记录绑定 UID", "Recorded UID")}</dt>
            <dd>
              <CopyValue value={recordedUID} zh={zh} />
            </dd>
          </div>
          <div>
            <dt>{t("当前上报 UID", "Reported UID")}</dt>
            <dd>
              <CopyValue value={conflictUID} zh={zh} />
            </dd>
          </div>
        </dl>
      </div>
    </div>
  );
}

export function StationRobotSection({
  station,
  siteNode,
  labels,
  powerNote,
  repairNote,
  power,
  cameraActive,
  zh,
  onZoom,
}: {
  station: StationItem;
  siteNode?: SiteNode;
  labels?: Record<string, string>;
  powerNote?: string;
  repairNote?: string;
  power: StationPower;
  cameraActive: boolean;
  zh: boolean;
  onZoom: (view: CameraView, trigger: HTMLElement) => void;
}) {
  const t = bilingual(zh);
  const powerNow = robotPowerState(labels);
  const powerDesired = robotPowerDesired(labels);
  const selfCheck = robotSelfCheckState(labels);
  const maintenance = robotMaintenanceState(labels);
  const repair = robotRepair(repairNote);
  const poseRobot = {
    key: `${station.metadata.namespace}/${station.metadata.name}`,
    node: station.metadata.name,
    namespace: station.metadata.namespace,
    labels,
    powerNote,
  };
  const powerActions: [RobotPowerAction, string][] = [
    ["power_on", t("上电", "Power on")],
    ["driver_on", t("启动驱动", "Start driver")],
    ["driver_off", t("关闭驱动", "Stop driver")],
    ["power_off", t("下电", "Power off")],
  ];
  const selfCheckClass =
    selfCheck === "ok"
      ? "status-online"
      : selfCheck === "failed"
        ? "status-failed"
        : "status-pending";
  return (
    <section className="station-detail-robot" aria-label={t("机器人", "Robot")}>
      <div className="station-detail-robot-head">
        <h4>
          <Power size={14} aria-hidden="true" />
          {t("机器人电源", "Robot power")}
        </h4>
        <div className="station-detail-power-facts">
          <span>
            <small>{t("期望", "Desired")}</small>
            <strong>{robotPowerStateLabel(powerDesired, zh)}</strong>
          </span>
          <span>
            <small>{t("现在", "Now")}</small>
            {powerNow ? (
              <span className={`status ${robotPowerStateClass(powerNow)}`}>
                <i />
                {robotPowerStateLabel(powerNow, zh)}
              </span>
            ) : (
              <span className="muted">{t("插件未上报", "No Addon report")}</span>
            )}
          </span>
          <span>
            <small>{t("自检", "Self-check")}</small>
            {selfCheck ? (
              <span className={`status ${selfCheckClass}`}>
                <i />
                {robotSelfCheckLabel(selfCheck, zh)}
              </span>
            ) : (
              <span className="muted">{t("未上报", "No report")}</span>
            )}
          </span>
          {maintenance && (
            <span>
              <small>{t("维护", "Maintenance")}</small>
              <span className="status status-pending">
                <i />
                {robotMaintenanceLabel(maintenance, zh)}
              </span>
            </span>
          )}
        </div>
      </div>
      <div className="station-detail-action-row">
        {powerActions.map(([action, label]) => (
          <button
            key={action}
            type="button"
            className="secondary-button"
            onClick={() => power.press(action, label)}
          >
            {label}
          </button>
        ))}
        <RobotPoseButton robots={[poseRobot]} zh={zh} />
        <RobotStopButton robots={[poseRobot]} zh={zh} />
        <RobotPoseStatus robot={poseRobot} zh={zh} />
      </div>
      {repair && repair.steps.length > 0 && (
        <div className="station-detail-diagnostics">
          <h5>
            {t("自动修复", "Automatic repair")} · {repair.phase} · {repair.cause}
            {repair.waiting ? ` · ${t("等待：", "waiting: ")}${repair.waiting}` : ""}
          </h5>
          <ol>
            {repair.steps.map((step, index) => (
              <li key={index}>
                <strong>
                  {formatClock(step.at, zh)} {robotRepairStepLabel(step.step, zh)} ·{" "}
                  {step.result || "…"}
                  {step.verdict ? ` · ${step.verdict}` : ""}
                </strong>
                {step.evidence && (
                  <small>
                    <code className="inline-code">{step.evidence}</code>
                  </small>
                )}
              </li>
            ))}
          </ol>
          {repair.history.length > 1 && (
            <small>
              {t("近几次：", "Recent: ")}
              {repair.history
                .map((item) => {
                  const steps = item.steps.map((step) => robotRepairStepLabel(step, zh)).join("→");
                  const phaseText = t(`（${item.phase}）`, ` (${item.phase})`);
                  return `${formatClock(item.started_at, zh)} ${item.cause} → ${steps}${phaseText}`;
                })
                .join(t("；", "; "))}
            </small>
          )}
        </div>
      )}
      {powerNote && (
        <p className="station-detail-power-note">
          <strong>{t("电源服务：", "Power service: ")}</strong>
          {powerNote}
        </p>
      )}
      <details className="station-detail-rules">
        <summary>{t("电源与维护规则", "Power and maintenance rules")}</summary>
        <p>
          {t(
            "期望状态保存在节点上；该上电没电或该运行的驱动停止时会自动恢复。急停或硬件故障时不会重拉。机器人正被 Run 使用时，下电和停驱动不等它结束，会立即打断它；先停驱动、等手臂落下，再下电。",
            "The desired state stays on the Node and is reconciled when power or the driver is unexpectedly lost. It is not restored during an emergency stop or hardware fault. Power-off and driver-off do not wait for a Run that is using the robot: they interrupt it at once. The driver stops first, the arms sink, then the power goes off.",
          )}
        </p>
      </details>
      <NodeCameras
        node={station.metadata.name}
        namespace={station.metadata.namespace}
        labels={labels}
        published={siteNode?.cameras}
        zh={zh}
        heading={t("实时相机", "Live cameras")}
        onOpen={onZoom}
        active={cameraActive}
      />
    </section>
  );
}

export function StationMetadataColumns({
  station,
  cluster,
  siteNode,
  admission,
  siteDataState,
  cameraIssues,
  conditions,
  zh,
}: {
  station: StationItem;
  cluster?: ClusterSummary;
  siteNode?: SiteNode;
  admission?: NodeAdmission;
  siteDataState: "loading" | "ready" | "unavailable";
  cameraIssues: ReturnType<typeof cameraCells>;
  conditions: ReturnType<typeof conditionView>;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const admissionFor = admissionLabels(admission, zh);
  const networkState = stationNetworkState(station);
  return (
    <div className="station-detail-columns">
      <section className="station-detail-column" aria-label={t("身份", "Identity")}>
        <h4>
          <Fingerprint size={14} aria-hidden="true" />
          {t("身份", "Identity")}
        </h4>
        <dl className="station-detail-fields">
          <DetailField label={t("记录名", "Record name")}>
            <CopyValue value={station.metadata.name} zh={zh} />
          </DetailField>
          <DetailField label={t("集群", "Cluster")}>
            <strong>{cluster?.name ?? t("集群未确定", "Cluster unresolved")}</strong>
          </DetailField>
          <DetailField label={t("集群 ID", "Cluster ID")}>
            <CopyValue value={cluster?.id} zh={zh} />
          </DetailField>
          <DetailField label={t("声明类型 / 型号", "Declared type / model")}>
            <strong>
              {[siteNode?.declared_type, siteNode?.declared_model].filter(Boolean).join(" · ") ||
                "—"}
            </strong>
          </DetailField>
          <DetailField label={t("观测类型 / 型号", "Observed type / model")}>
            <strong>
              {[siteNode?.observed_type, siteNode?.observed_model].filter(Boolean).join(" · ") ||
                "—"}
              {siteNode?.identity_verified && (
                <small className={siteNode.identity_verified === "False" ? "is-alert" : undefined}>
                  {siteNode.identity_verified}
                  {siteNode.identity_reason ? ` · ${siteNode.identity_reason}` : ""}
                </small>
              )}
            </strong>
          </DetailField>
          <DetailField label="Node UID">
            <CopyValue value={station.spec.nodeUID} zh={zh} />
          </DetailField>
          <DetailField label="System UUID">
            <CopyValue value={station.status?.observation?.systemUUID} zh={zh} />
          </DetailField>
        </dl>
        {cameraIssues.length > 0 && (
          <div className="station-detail-diagnostics">
            <h5>{t("相机诊断", "Camera diagnostics")}</h5>
            <ul>
              {cameraIssues.map((cell) => (
                <li key={cell.view}>
                  <strong>
                    {cell.name} · {cell.badge}
                  </strong>
                  {(cell.note || cell.advice) && (
                    <small>{[cell.note, cell.advice].filter(Boolean).join(" · ")}</small>
                  )}
                </li>
              ))}
            </ul>
          </div>
        )}
      </section>

      <section className="station-detail-column" aria-label={t("网络与入网", "Network and admission")}>
        <h4>
          <KeyRound size={14} aria-hidden="true" />
          {t("网络与入网", "Network and admission")}
        </h4>
        {siteDataState === "loading" && (
          <p className="station-detail-note" role="status">
            {t("正在读取网络与入网信息…", "Loading network and admission details…")}
          </p>
        )}
        {siteDataState === "unavailable" && (
          <p className="station-detail-note">
            {t("网络与入网信息暂不可用。", "Network and admission details are unavailable.")}
          </p>
        )}
        <dl className="station-detail-fields">
          <DetailField label={t("网络已验证", "Network verified")}>
            <NetworkBadge state={networkState} zh={zh} />
          </DetailField>
          <DetailField label={t("WireGuard 公钥", "WireGuard public key")} wide>
            <CopyValue value={siteNode?.network?.public_key ?? admission?.public_key} zh={zh} />
          </DetailField>
          <DetailField label={t("隧道地址", "Tunnel address")} wide>
            <CopyValue value={admission?.tunnel_address} zh={zh} />
          </DetailField>
          <DetailField label={t("入网状态", "Admission status")}>
            <span
              className={`status ${admission ? admissionStateClass(admission.state) : "status-stopped"}`}
            >
              <i />
              {admissionFor.state}
            </span>
          </DetailField>
          <DetailField label={t("发码人", "Issued by")}>
            <strong>{admissionFor.issuer}</strong>
          </DetailField>
          <DetailField label={t("过期时间", "Expires")}>
            <strong>{formatChinaDateTime(admission?.expires_at)}</strong>
          </DetailField>
          <DetailField label={t("SSH 登录", "SSH login")} wide>
            {admission?.ssh_login ? (
              <code className="inline-code">{admission.ssh_login}</code>
            ) : (
              <strong>—</strong>
            )}
          </DetailField>
          <DetailField label={t("SSH 主机指纹", "SSH host fingerprint")} wide>
            <CopyValue value={admission?.ssh_host_key} zh={zh} />
          </DetailField>
          {admission?.reason && (
            <DetailField label={t("入网说明", "Admission detail")} wide>
              <strong>{admission.reason}</strong>
            </DetailField>
          )}
        </dl>
        {siteDataState === "ready" && !siteNode && (
          <p className="station-detail-note">
            {t("该节点当前不在场站网络中。", "This node is not currently in the site network.")}
          </p>
        )}
      </section>

      <section className="station-detail-column" aria-label={t("条件", "Conditions")}>
        <h4>
          <ListFilter size={14} aria-hidden="true" />
          {t("条件", "Conditions")}
        </h4>
        {conditions.length > 0 ? (
          <ul className="station-condition-list">
            {conditions.map((condition) => (
              <li key={condition.type}>
                <div className="station-condition-main">
                  <strong>{condition.label}</strong>
                  <small>{condition.type}</small>
                </div>
                <div className="station-condition-side">
                  <span className={`station-condition-pill is-${condition.status.toLowerCase()}`}>
                    <i />
                    {condition.status}
                  </span>
                  {condition.lastTransitionTime && (
                    <small title={formatChinaDateTime(condition.lastTransitionTime)}>
                      {condition.relativeTime}
                    </small>
                  )}
                </div>
                {(condition.reason || condition.message) && (
                  <small className="station-condition-detail">
                    {[condition.reason, condition.message].filter(Boolean).join(" · ")}
                  </small>
                )}
              </li>
            ))}
          </ul>
        ) : (
          <p className="station-detail-note">{t("暂无条件上报", "No conditions reported")}</p>
        )}
      </section>
    </div>
  );
}

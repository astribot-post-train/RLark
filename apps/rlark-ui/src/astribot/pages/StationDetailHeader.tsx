import { AlertTriangle } from "lucide-react";
import type { ClusterSummary } from "../../types";
import { StatusPill } from "../components/StatusPill";
import { isControlPlaneLabels } from "../lib/nodeRole";
import type { StationItem } from "../api";
import { bilingual } from "../i18n";
import { stationHasNodeUIDConflict } from "../lib/nodeRemoval";
import type { NodeAdmission } from "../lib/siteNodeDisplay";
import {
  shortUID,
  stationPhase,
  stationPhaseLabel,
  stationStatusClass,
} from "../lib/stationDisplay";
import { stationDeleteReason } from "../lib/stationDrawer";
import { stationDetailsID } from "../lib/stationElementIDs";
import { CopyValue } from "./StationFields";

export interface StationRecordActionsProps {
  station: StationItem;
  cluster?: ClusterSummary;
  admission?: NodeAdmission;
  hasNode: boolean;
  deleting: boolean;
  admissionPending: "reissue" | "revoke" | "";
  zh: boolean;
  onRefresh: () => void;
  onReissue: () => void;
  onRevoke: () => void;
  onDelete: () => void;
  onDismiss: () => void;
}

interface RecordAction {
  id: "reissue" | "revoke" | "delete";
  label: string;
  // Why it cannot be done; empty when it can.
  reason: string;
  disabled: boolean;
  danger?: boolean;
  onClick: () => void;
}

function recordActions({
  station,
  cluster,
  admission,
  hasNode,
  deleting,
  admissionPending,
  zh,
  onReissue,
  onRevoke,
  onDelete,
}: StationRecordActionsProps): RecordAction[] {
  const t = bilingual(zh);
  const clusterReason = cluster ? "" : t("集群未确定。", "The cluster is unresolved.");
  const admissionReason = admission
    ? ""
    : t("该节点没有入网记录。", "This node has no admission record.");
  const revokeReason = clusterReason || admissionReason;
  const deleteReason = stationDeleteReason(station, hasNode, zh);
  const reissuing = admissionPending === "reissue";
  const revoking = admissionPending === "revoke";
  const deleteLabel = stationHasNodeUIDConflict(station)
    ? t("清除旧登记", "Clear stale enrollment")
    : t("删除记录", "Delete record");
  return [
    {
      id: "reissue",
      label: reissuing ? t("重发中…", "Reissuing…") : t("重发入网码", "Reissue code"),
      reason: clusterReason,
      disabled: Boolean(clusterReason) || reissuing || deleting,
      onClick: onReissue,
    },
    {
      id: "revoke",
      label: revoking ? t("作废中…", "Revoking…") : t("作废入网码", "Revoke code"),
      reason: revokeReason,
      disabled: Boolean(revokeReason) || revoking || deleting,
      onClick: onRevoke,
    },
    {
      id: "delete",
      label: deleting ? t("删除中…", "Deleting…") : deleteLabel,
      reason: deleteReason,
      disabled: Boolean(deleteReason) || deleting || Boolean(admissionPending),
      danger: true,
      onClick: onDelete,
    },
  ];
}

function StationRecordActions(props: StationRecordActionsProps) {
  const { station, zh, onRefresh, onDismiss } = props;
  const t = bilingual(zh);
  const reasonID = (action: RecordAction) => `${stationDetailsID(station)}-${action.id}-reason`;
  const actions = recordActions(props);
  const closeLabel = t("关闭详情", "Close details");
  return (
    <div className="station-detail-actions">
      <div
        className="station-detail-action-row"
        role="group"
        aria-label={t("记录操作", "Record actions")}
      >
        <button type="button" className="secondary-button" onClick={onRefresh}>
          {t("重新检测", "Re-check")}
        </button>
        {actions.map((action) => (
          <button
            key={action.id}
            type="button"
            className={`secondary-button${action.danger ? " danger" : ""}`}
            disabled={action.disabled}
            aria-describedby={action.reason ? reasonID(action) : undefined}
            onClick={action.onClick}
          >
            {action.label}
          </button>
        ))}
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
      {actions
        .filter((action) => action.reason)
        .map((action) => (
          <small key={action.id} id={reasonID(action)} className="station-detail-reason">
            {action.reason}
          </small>
        ))}
    </div>
  );
}

export function StationDetailHeader({
  labels,
  ...record
}: StationRecordActionsProps & { labels?: Record<string, string> }) {
  const { station, zh } = record;
  const t = bilingual(zh);
  const phase = stationPhase(station);
  return (
    <header className="station-detail-head">
      <div className="station-detail-title">
        <span className="station-detail-eyebrow">{t("节点详情", "Node details")}</span>
        <div className="station-detail-name">
          <h3 id={`${stationDetailsID(station)}-title`} data-detail-title tabIndex={-1}>
            {station.metadata.name}
          </h3>
          <StatusPill tone={stationStatusClass(phase)}>{stationPhaseLabel(phase, zh)}</StatusPill>
        </div>
        <small className="station-detail-sub">
          {isControlPlaneLabels(labels) && (
            <span className="control-plane-badge">{t("控制面", "Control plane")}</span>
          )}
          <span>UID {shortUID(station.spec.nodeUID)}</span>
        </small>
      </div>
      <StationRecordActions {...record} />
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

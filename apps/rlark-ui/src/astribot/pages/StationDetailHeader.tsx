import { AlertTriangle } from "lucide-react";
import type { ClusterSummary } from "../../types";
import { isControlPlaneLabels } from "../../utils/nodeVisibility";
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

function StationRecordActions({
  station,
  cluster,
  admission,
  hasNode,
  deleting,
  admissionPending,
  zh,
  onRefresh,
  onReissue,
  onRevoke,
  onDelete,
  onDismiss,
}: StationRecordActionsProps) {
  const t = bilingual(zh);
  const detailsID = stationDetailsID(station);
  const reissueReason = cluster ? "" : t("集群未确定。", "The cluster is unresolved.");
  const revokeReason =
    cluster && !admission
      ? t("该节点没有入网记录。", "This node has no admission record.")
      : reissueReason;
  const deleteReason = stationDeleteReason(station, hasNode, zh);
  const reissueDisabled = Boolean(reissueReason) || admissionPending === "reissue" || deleting;
  const revokeDisabled = Boolean(revokeReason) || admissionPending === "revoke" || deleting;
  const deleteDisabled = Boolean(deleteReason) || deleting || Boolean(admissionPending);
  const idleDeleteLabel = stationHasNodeUIDConflict(station)
    ? t("清除旧登记", "Clear stale enrollment")
    : t("删除记录", "Delete record");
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
          aria-describedby={deleteReason ? `${detailsID}-delete-reason` : undefined}
          onClick={onDelete}
        >
          {deleting ? t("删除中…", "Deleting…") : idleDeleteLabel}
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
        <small id={`${detailsID}-delete-reason`} className="station-detail-reason">
          {deleteReason}
        </small>
      )}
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
          <span className={`status ${stationStatusClass(phase)}`}>
            <i />
            {stationPhaseLabel(phase, zh)}
          </span>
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

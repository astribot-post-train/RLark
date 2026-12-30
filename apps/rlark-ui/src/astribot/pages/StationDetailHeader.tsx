import { useEffect, useId, useRef, useState } from "react";
import { AlertTriangle, ChevronDown, MoreHorizontal, RefreshCw, X } from "lucide-react";
import { Fact } from "../components/Fact";
import { StatusPill } from "../components/StatusPill";
import { isControlPlaneLabels } from "../lib/nodeRole";
import { bilingual } from "../i18n";
import { robotPlace } from "../lib/robotPlace";
import { stationHasNodeUIDConflict } from "../lib/stationRecord";
import {
  shortUID,
  stationPhase,
  stationPhaseLabel,
  stationStatusClass,
} from "../lib/stationDisplay";
import { stationDeleteReason } from "../lib/stationDrawer";
import { stationDetailsID } from "../lib/stationElementIDs";
import { CopyValue } from "./StationFields";
import type { StationView } from "./stationView";

// What can be done with the station's record, and which of it is under way.
export interface StationRecordControl {
  deleting: boolean;
  admissionPending: "reissue" | "revoke" | "";
  onReissue: () => void;
  onRevoke: () => void;
  onDelete: () => void;
}

export interface StationDetailHeaderProps {
  view: StationView;
  record: StationRecordControl;
  onRefresh: () => void;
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

function recordActions(
  { item: station, cluster, admission, hasNode, zh }: StationView,
  { deleting, admissionPending, onReissue, onRevoke, onDelete }: StationRecordControl,
): RecordAction[] {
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

function drawerIP(view: StationView): string {
  const tunnel = view.item.status?.tunnelAddress?.split("/")[0];
  if (tunnel) return tunnel;
  const admitted = view.admission?.tunnel_address?.split("/")[0];
  if (admitted) return admitted;
  const addresses = (view.node as { status?: { addresses?: { type?: string; address: string }[] } }).status?.addresses ?? [];
  return (addresses.find((item) => item.type === "InternalIP") ?? addresses[0])?.address ?? "";
}

// Compact drawer header actions: [重新检测] + [⋯ 记录操作 ▾] popover + [✕ 关闭].
function StationRecordActions({ view, record, onRefresh, onDismiss }: StationDetailHeaderProps) {
  const { item: station, zh } = view;
  const t = bilingual(zh);
  const [menuOpen, setMenuOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);
  const menuID = useId();
  const reasonID = (action: RecordAction) => `${stationDetailsID(station)}-${action.id}-reason`;
  const actions = recordActions(view, record);
  const closeLabel = t("关闭详情", "Close details");

  useEffect(() => {
    if (!menuOpen) return;
    const onMouseDown = (event: MouseEvent) => {
      if (!wrapRef.current?.contains(event.target as Node)) setMenuOpen(false);
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.stopPropagation();
        setMenuOpen(false);
      }
    };
    document.addEventListener("mousedown", onMouseDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onMouseDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [menuOpen]);

  return (
    <div className="station-detail-actions">
      <div
        className="station-detail-action-row"
        role="group"
        aria-label={t("记录操作", "Record actions")}
      >
        <button type="button" className="secondary-button station-detail-recheck" onClick={onRefresh}>
          <RefreshCw size={13} aria-hidden="true" />
          {t("重新检测", "Re-check")}
        </button>
        <div ref={wrapRef} className="station-record-menu-wrap">
          <button
            type="button"
            className="secondary-button station-record-menu-btn"
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            aria-controls={menuID}
            onClick={() => setMenuOpen((value) => !value)}
          >
            <MoreHorizontal size={14} aria-hidden="true" />
            {t("记录操作", "Actions")}
            <ChevronDown size={12} aria-hidden="true" />
          </button>
          {menuOpen && (
            <div
              id={menuID}
              className="station-record-menu"
              role="menu"
              aria-label={t("记录操作", "Record actions")}
            >
              {actions.map((action) => (
                <div key={action.id} className="station-record-menu-item">
                  <button
                    type="button"
                    role="menuitem"
                    className={`station-record-menu-action${action.danger ? " is-danger" : ""}`}
                    disabled={action.disabled}
                    aria-describedby={action.reason ? reasonID(action) : undefined}
                    onClick={() => {
                      setMenuOpen(false);
                      action.onClick();
                    }}
                  >
                    {action.label}
                  </button>
                  {action.reason && (
                    <small id={reasonID(action)} className="station-detail-reason">
                      {action.reason}
                    </small>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
        <button
          type="button"
          className="secondary-button station-detail-dismiss"
          onClick={onDismiss}
          aria-label={closeLabel}
          title={closeLabel}
        >
          <X size={15} aria-hidden="true" />
          {t("关闭", "Close")}
        </button>
      </div>
    </div>
  );
}

export function StationDetailHeader(props: StationDetailHeaderProps) {
  const { view } = props;
  const { item: station, labels, node, zh } = view;
  const t = bilingual(zh);
  const phase = stationPhase(station);
  const place = robotPlace(labels);
  const serial = (node.metadata.annotations?.["rlark.io/body-serial"] ?? "").trim();
  const ip = drawerIP(view);
  const titleText = place ? `${place} · ${station.metadata.name}` : station.metadata.name;
  return (
    <header className="station-detail-head">
      <div className="station-detail-head-top">
        <div className="station-detail-title">
          <div className="station-detail-name">
            <h3 id={`${stationDetailsID(station)}-title`} data-detail-title tabIndex={-1}>
              {titleText}
            </h3>
            <StatusPill tone={stationStatusClass(phase)}>{stationPhaseLabel(phase, zh)}</StatusPill>
            {isControlPlaneLabels(labels) && (
              <span className="control-plane-badge">{t("控制面", "Control plane")}</span>
            )}
          </div>
          <small className="station-detail-sub">
            {serial ? <span>{serial}</span> : <span>UID {shortUID(station.spec.nodeUID)}</span>}
            {ip && <span>· {ip}</span>}
          </small>
        </div>
        <StationRecordActions {...props} />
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
          <Fact label={t("记录绑定 UID", "Recorded UID")}>
            <CopyValue value={recordedUID} zh={zh} />
          </Fact>
          <Fact label={t("当前上报 UID", "Reported UID")}>
            <CopyValue value={conflictUID} zh={zh} />
          </Fact>
        </dl>
      </div>
    </div>
  );
}

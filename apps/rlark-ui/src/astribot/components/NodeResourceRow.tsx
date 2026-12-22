import type { MouseEvent } from "react";
import { Ban, Info, LockOpen, Trash2 } from "lucide-react";
import { AdminNodeRowMenu } from "../../components/NodeResourceBrowser";
import { StatusBadge } from "../../components/shared";
import type { Phase } from "../../data";
import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import { categoryLabels, getNodeCategories, getNodeResourceSummary } from "../../utils/nodes";
import { nodeSchedulingState } from "../../utils/nodeState";
import { bilingual } from "../i18n";
import type { Machine } from "../lib/machine";
import type { NodeNetworkDisplay } from "../lib/nodeNetwork";
import { removalStageLabel } from "../lib/nodeRemoval";
import { NodeLinkState } from "./NodeNetworkAddresses";
import { useRemovalProgress } from "./removalProgressContext";
import { RobotHolderSwitch } from "./RobotHolderSwitch";

export interface AdminActions {
  onToggleScheduling?: (node: CRDNode) => void;
  updatingNode?: string | null;
  onUnmanageNode?: (node: CRDNode) => void;
  onDrainNode?: (node: CRDNode) => void;
  onUndrainNode?: (node: CRDNode) => void;
  // Each row can remove its node; the list is refreshed once it is gone.
  removable?: boolean;
}

const stopping = (action: () => void) => (event: MouseEvent) => {
  event.stopPropagation();
  action();
};

export function NodeTypeList({ node, zh }: { node: CRDNode; zh: boolean }) {
  return (
    <span className="node-type-list">
      {getNodeCategories(node).map((category) => {
        const { icon: Icon, zh: zhText, en } = categoryLabels[category];
        return <span key={category} className={`node-type-cell cat-${category}`}><Icon size={13} />{bilingual(zh)(zhText, en)}</span>;
      })}
    </span>
  );
}

export function NodeResourceLines({ node, zh }: { node: CRDNode; zh: boolean }) {
  const resource = getNodeResourceSummary(node, zh);
  const unlabeled = bilingual(zh)("未标注", "Unlabeled");
  return (
    <span className="node-row-resource" title={resource.lines.map((line) => `${line.secondary} ${line.primary}`).join("\n")}>
      {resource.lines.map((line) => (
        <span className={`node-row-resource-line ${line.kind}`} key={line.key}>
          <strong className={line.label === unlabeled ? "unlabeled" : undefined}>{line.label}</strong>
          <i aria-hidden="true">·</i>
          <small>{line.amount}</small>
        </span>
      ))}
      {resource.lines.length === 0 && <small>{resource.primary}</small>}
    </span>
  );
}

export function NodeStatusCell({
  node, c, zh, phase, machine, network, removal, removalStage, offlineInfoOpen, onToggleOfflineInfo,
}: {
  node: CRDNode; c: Copy; zh: boolean; phase: Phase; machine?: Machine; network?: NodeNetworkDisplay;
  removal?: "active" | "failed" | "succeeded"; removalStage?: string; offlineInfoOpen: boolean; onToggleOfflineInfo: () => void;
}) {
  const t = bilingual(zh);
  const lastHeartbeat = node.status?.lastHeartbeatTime;
  const offlineTitle = lastHeartbeat
    ? `${t("上次在线：", "Last online: ")}${new Date(lastHeartbeat).toLocaleString(t("zh-CN", "en-US"))}`
    : t("上次在线时间未知", "Last online time unavailable");
  const removalLabel = { active: t("删除中", "Removing"), failed: t("已停下", "Stopped"), succeeded: t("已删除", "Removed") };
  const removalTitle = {
    active: `${removalLabel.active} · ${removalStageLabel(removalStage ?? "Preflight", zh)}`,
    failed: t("删除已停下，可打开详情重试", "Removal stopped; open details to retry"),
    succeeded: removalLabel.succeeded,
  };
  return (
    <span className="node-row-status">
      <span className="node-row-status-line">
        <StatusBadge phase={phase} copy={c} />
        <RobotHolderSwitch node={node} machine={machine} zh={zh} />
        {removal && <span className={`node-removal-pill ${removal}`} title={removalTitle[removal]}>{removalLabel[removal]}</span>}
        {phase === "Offline" && (
          <span className="node-offline-info-wrap">
            <button type="button" className="node-offline-info" aria-label={offlineTitle} aria-expanded={offlineInfoOpen} onClick={stopping(onToggleOfflineInfo)}>
              <Info size={13} />
            </button>
            {offlineInfoOpen && <span className="node-offline-info-tooltip" role="status">{offlineTitle}</span>}
          </span>
        )}
      </span>
      <NodeLinkState network={network} zh={zh} />
    </span>
  );
}

// An administrator's row actions: cordon or the full scheduling menu, and the node's removal or its progress.
export function NodeAdminActions({ node, zh, clusterID, removal, controlPlane, onRemove, admin, onToggleScheduling }: {
  node: CRDNode; zh: boolean; clusterID: string; removal?: "active" | "failed" | "succeeded";
  controlPlane: boolean; onRemove: () => void; admin: AdminActions; onToggleScheduling: (node: CRDNode) => void;
}) {
  const t = bilingual(zh);
  const { openDrawer, retry } = useRemovalProgress();
  const { updatingNode, onUnmanageNode, onDrainNode, onUndrainNode, removable } = admin;
  const name = node.metadata.name;
  const cordoned = node.spec.unschedulable;
  const updating = updatingNode === name || removal === "active";
  // Its cluster ends with its control plane: that is not a node's removal.
  const removeRefused = t("控制面不能删：删了整个集群就没了", "A control plane cannot be removed: its cluster would end with it");
  const button = "secondary-button node-scheduling-button";
  return (
    <span className="node-scheduling-actions">
      <span className={`node-scheduling-state${cordoned ? " cordoned" : ""}`}>
        {cordoned ? t("已封锁", "Cordoned") : t("可调度", "Schedulable")}
      </span>
      {onUnmanageNode && onDrainNode && onUndrainNode ? (
        <AdminNodeRowMenu
          node={node} schedulingKind={nodeSchedulingState(node).kind} updating={updating} zh={zh}
          runningJobs={node.status?.activeWorkloads?.rlarkManaged ?? 0}
          onToggleScheduling={() => onToggleScheduling(node)} onDrain={() => onDrainNode(node)}
          onUndrain={() => onUndrainNode(node)} onUnmanage={() => onUnmanageNode(node)}
        />
      ) : (
        <button type="button" className={`secondary-button${cordoned ? "" : " danger"} node-scheduling-button`} disabled={updating} onClick={stopping(() => onToggleScheduling(node))}>
          {cordoned ? <LockOpen size={14} /> : <Ban size={14} />}
          {updatingNode === name ? t("处理中", "Updating") : cordoned ? t("解封", "Uncordon") : t("封锁", "Cordon")}
        </button>
      )}
      {removable && (removal === "active" || removal === "failed") && (
        <span className="node-removal-actions">
          <button type="button" className={button} onClick={stopping(() => openDrawer(clusterID, name))}>{t("查看进度", "View progress")}</button>
          {removal === "failed" && (
            <button type="button" className={`${button} danger`} onClick={stopping(() => void retry(clusterID, name))}>{t("重试", "Retry")}</button>
          )}
        </span>
      )}
      {removable && !removal && (
        <button type="button" className={`${button} danger`} disabled={controlPlane} title={controlPlane ? removeRefused : undefined} onClick={stopping(onRemove)}>
          <Trash2 size={14} />{t("删除", "Remove")}
        </button>
      )}
      {removable && controlPlane && <small className="node-remove-refused">{removeRefused}</small>}
    </span>
  );
}

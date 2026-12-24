import type { MouseEvent } from "react";
import { Trash2 } from "lucide-react";
import { AdminNodeRowMenu } from "../../components/NodeResourceBrowser";
import type { CRDNode } from "../../types";
import { nodeSchedulingState } from "../../utils/nodeState";
import { bilingual } from "../i18n";
import type { RemovalOutcome } from "./removalEntries";
import { useRemovalProgress } from "./removalProgressContext";

export interface AdminActions {
  onToggleScheduling: (node: CRDNode) => void;
  // The node a scheduling change is being written to.
  updatingNode: string | null;
  onUnmanageNode: (node: CRDNode) => void;
  onDrainNode: (node: CRDNode) => void;
  onUndrainNode: (node: CRDNode) => void;
  // Each row can remove its node; the list is refreshed once it is gone.
  removable?: boolean;
}

// A press on a control of the row, which is none on the row.
const stopping = (action: () => void) => (event: MouseEvent) => {
  event.stopPropagation();
  action();
};

const actionButton = "secondary-button node-scheduling-button";

// An administrator's row actions: the scheduling menu, and the node's removal or its progress.
export function NodeAdminActions({ node, zh, clusterID, removal, controlPlane, onRemove, admin }: {
  node: CRDNode; zh: boolean; clusterID: string; removal?: RemovalOutcome;
  controlPlane: boolean; onRemove: () => void; admin: AdminActions;
}) {
  const t = bilingual(zh);
  const cordoned = node.spec.unschedulable;
  return (
    <span className="node-scheduling-actions">
      <span className={`node-scheduling-state${cordoned ? " cordoned" : ""}`}>
        {cordoned ? t("已封锁", "Cordoned") : t("可调度", "Schedulable")}
      </span>
      <AdminNodeRowMenu
        node={node} schedulingKind={nodeSchedulingState(node).kind} zh={zh}
        updating={admin.updatingNode === node.metadata.name || removal === "active"}
        runningJobs={node.status?.activeWorkloads?.rlarkManaged ?? 0}
        onToggleScheduling={() => admin.onToggleScheduling(node)} onDrain={() => admin.onDrainNode(node)}
        onUndrain={() => admin.onUndrainNode(node)} onUnmanage={() => admin.onUnmanageNode(node)}
      />
      {admin.removable && (
        <NodeRemovalActions
          name={node.metadata.name} clusterID={clusterID} removal={removal} controlPlane={controlPlane} onRemove={onRemove} zh={zh}
        />
      )}
    </span>
  );
}

// Removes the node, or follows the removal that runs or stopped.
function NodeRemovalActions({ name, clusterID, removal, controlPlane, onRemove, zh }: {
  name: string; clusterID: string; removal?: RemovalOutcome; controlPlane: boolean; onRemove: () => void; zh: boolean;
}) {
  const t = bilingual(zh);
  const { openDrawer, retry } = useRemovalProgress();
  // Its cluster ends with its control plane: that is not a node's removal.
  const refused = t("控制面不能删：删了整个集群就没了", "A control plane cannot be removed: its cluster would end with it");
  return (
    <>
      {(removal === "active" || removal === "failed") && (
        <span className="node-removal-actions">
          <button type="button" className={actionButton} onClick={stopping(() => openDrawer(clusterID, name))}>
            {t("查看进度", "View progress")}
          </button>
          {removal === "failed" && (
            <button type="button" className={`${actionButton} danger`} onClick={stopping(() => void retry(clusterID, name))}>
              {t("重试", "Retry")}
            </button>
          )}
        </span>
      )}
      {!removal && (
        <button
          type="button" className={`${actionButton} danger`} disabled={controlPlane}
          title={controlPlane ? refused : undefined} onClick={stopping(onRemove)}
        >
          <Trash2 size={14} />{t("删除", "Remove")}
        </button>
      )}
      {controlPlane && <small className="node-remove-refused">{refused}</small>}
    </>
  );
}

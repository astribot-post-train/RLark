import { ChevronRight, Info } from "lucide-react";
import { StatusBadge } from "../../components/shared";
import type { Phase } from "../../data";
import type { Copy } from "../../i18n";
import type { ClusterSummary, CRDNode } from "../../types";
import { categoryLabels, getNodeCategories, getNodeResourceSummary } from "../../utils/nodes";
import { getNodeAllLabels } from "../../utils/nodeVisibility";
import { nodeWorkloadKey, type NodeWorkload } from "../../utils/nodeWorkloads";
import { bilingual } from "../i18n";
import { nodeLabel } from "../lib/displayName";
import type { Machine } from "../lib/machine";
import { machineLANKey } from "../lib/machineLAN";
import { nodeLinkHealth, type NodeNetworkDisplay } from "../lib/nodeNetwork";
import { removalStageLabel, removalStageProgress } from "../lib/nodeRemoval";
import { isControlPlaneLabels } from "../lib/nodeRole";
import { vendorHolds } from "../lib/robotHolder";
import { keyOf } from "../lib/stationKeys";
import { ClusterName } from "./ClusterName";
import { NodeAdminActions, type AdminActions } from "./NodeAdminActions";
import { NodeName } from "./NodeName";
import { NodeLinkState, NodeNetworkAddresses } from "./NodeNetworkAddresses";
import { entryOutcome, type RemovalOutcome } from "./removalEntries";
import { useRemovalProgress } from "./removalProgressContext";
import { RobotHolderSwitch } from "./RobotHolderSwitch";
import { namespaceOf, phaseOf } from "./useNodeBrowserFilters";

// What every row of a node table is drawn from.
export interface NodeRowSources {
  c: Copy;
  zh: boolean;
  clusters: ClusterSummary[];
  // By namespace/name; machines and lan are the robots' Machines by node name and their addresses by machineLANKey.
  networks: Record<string, NodeNetworkDisplay>;
  workloads: Record<string, NodeWorkload>;
  machines: Record<string, Machine>;
  lan: Record<string, string>;
  // The nodes chosen, by namespace/name, where the page selects them.
  selection?: { keys: Set<string>; choose: (keys: string[], on: boolean) => void };
  // What an administrator may do with a node, on the page that offers it.
  admin?: AdminActions;
  onSelectNode: (name: string) => void;
  onRemove: (node: CRDNode) => void;
}

export function NodeRow({ node, clusterID, location, columnsClass, sources, offlineInfoOpen, onToggleOfflineInfo }: {
  node: CRDNode; clusterID: string; location: string; columnsClass: string; sources: NodeRowSources;
  offlineInfoOpen: boolean; onToggleOfflineInfo: () => void;
}) {
  const { c, zh, clusters, selection, admin } = sources;
  const t = bilingual(zh);
  const { entryFor } = useRemovalProgress();
  const name = node.metadata.name;
  const key = keyOf(node);
  const network = sources.networks[key];
  const selected = selection?.keys.has(key) ?? false;
  const removalEntry = entryFor(clusterID, name);
  const removal = removalEntry && entryOutcome(removalEntry);
  const removalStage = removalEntry?.operation?.status?.stage;
  const controlPlane = isControlPlaneLabels(getNodeAllLabels(node));
  const linkDown = network?.site && nodeLinkHealth(network.site) === "down";
  return (
    <div className={`node-resource-row${columnsClass}${selected ? " selected" : ""}${linkDown ? " link-down" : ""}`}>
      {selection && (
        <span className="node-batch-checkbox">
          <input
            type="checkbox" checked={selected} aria-label={`${t("选择节点", "Select node")} ${nodeLabel(node)}`}
            onClick={(event) => event.stopPropagation()} onChange={() => selection.choose([key], !selected)}
          />
        </span>
      )}
      <NodeNameCell node={node} controlPlane={controlPlane} onSelect={() => sources.onSelectNode(name)} zh={zh} />
      <NodeTypeList node={node} zh={zh} />
      <NodeStatusCell
        node={node} c={c} zh={zh} machine={sources.machines[name]} network={network}
        removal={removal} removalStage={removalStage} offlineInfoOpen={offlineInfoOpen} onToggleOfflineInfo={onToggleOfflineInfo}
      />
      <span className="node-row-meta" title={namespaceOf(node)}>
        <ClusterName clusters={clusters} namespace={namespaceOf(node)} stacked />
      </span>
      <span className="node-row-location" title={location}>{location}</span>
      <NodeNetworkAddresses node={node} network={network} lan={sources.lan[machineLANKey(clusterID, name)]} zh={zh} />
      <NodeResourceLines node={node} zh={zh} />
      <NodeTaskCell workload={sources.workloads[nodeWorkloadKey(node)]} zh={zh} />
      <NodeRowActions
        node={node} clusterID={clusterID} removal={removal} controlPlane={controlPlane}
        admin={admin} onRemove={() => sources.onRemove(node)} zh={zh}
      />
      {removal === "active" && (
        <span className="node-row-removal-progress" aria-label={t("删除进度", "Removal progress")}>
          <i style={{ width: `${removalStageProgress(removalStage)}%` }} />
        </span>
      )}
    </div>
  );
}

function NodeNameCell({ node, controlPlane, onSelect, zh }: { node: CRDNode; controlPlane: boolean; onSelect: () => void; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <button type="button" className="node-row-primary node-detail-link" aria-label={`${t("查看节点", "View node")} ${nodeLabel(node)}`} onClick={onSelect}>
      <span className={`node-status-ring ${phaseOf(node).toLowerCase()}`} />
      <strong className="node-row-name"><NodeName node={node} /></strong>
      {controlPlane && (
        <span className="control-plane-badge" title={t("这台是所在集群的控制面", "This node is its cluster's control plane")}>
          {t("控制面", "Control plane")}
        </span>
      )}
    </button>
  );
}

function NodeTypeList({ node, zh }: { node: CRDNode; zh: boolean }) {
  return (
    <span className="node-type-list">
      {getNodeCategories(node).map((category) => {
        const { icon: Icon, zh: zhText, en } = categoryLabels[category];
        return <span key={category} className={`node-type-cell cat-${category}`}><Icon size={13} />{bilingual(zh)(zhText, en)}</span>;
      })}
    </span>
  );
}

function NodeResourceLines({ node, zh }: { node: CRDNode; zh: boolean }) {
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

function NodeStatusCell({
  node, c, zh, machine, network, removal, removalStage, offlineInfoOpen, onToggleOfflineInfo,
}: {
  node: CRDNode; c: Copy; zh: boolean; machine?: Machine; network?: NodeNetworkDisplay;
  removal?: RemovalOutcome; removalStage?: string; offlineInfoOpen: boolean; onToggleOfflineInfo: () => void;
}) {
  const t = bilingual(zh);
  const phase = phaseOf(node) as Phase;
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
            <button
              type="button" className="node-offline-info" aria-label={offlineTitle} aria-expanded={offlineInfoOpen}
              onClick={(event) => {
                event.stopPropagation();
                onToggleOfflineInfo();
              }}
            >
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

function NodeTaskCell({ workload, zh }: { workload?: NodeWorkload; zh: boolean }) {
  const t = bilingual(zh);
  const { jobs, workers } = workload ?? { jobs: [], workers: 0 };
  return (
    <span className="node-row-task" title={jobs.join(t("、", ", "))}>
      <i className={`embodied-task-dot ${jobs.length ? "active" : "idle"}`} />
      {jobs.length ? t(`${jobs.length} 个任务 · ${workers} 个 Worker`, `${jobs.length} jobs · ${workers} workers`) : t("无", "None")}
    </span>
  );
}

// The row's last cell: what an administrator may do with the node, or the way to its details.
function NodeRowActions({ node, clusterID, removal, controlPlane, admin, onRemove, zh }: {
  node: CRDNode; clusterID: string; removal?: RemovalOutcome; controlPlane: boolean; admin?: AdminActions; onRemove: () => void; zh: boolean;
}) {
  if (!admin) return <ChevronRight size={15} className="node-row-chevron" />;
  if (vendorHolds(node.metadata.labels)) {
    return (
      <span className="node-scheduling-actions">
        <span className="node-scheduling-state">{bilingual(zh)("归厂商使用", "Vendor's")}</span>
      </span>
    );
  }
  return <NodeAdminActions node={node} zh={zh} clusterID={clusterID} removal={removal} controlPlane={controlPlane} onRemove={onRemove} admin={admin} />;
}

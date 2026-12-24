import type { MouseEvent } from "react";
import { ChevronRight, CloudCog, MoreHorizontal } from "lucide-react";
import { ColumnFilterButton, RefreshOverlay } from "../../components/shared";
import { ClusterStatus } from "../components/ClusterStatus";
import { NodeName } from "../components/NodeName";
import { bilingual } from "../i18n";
import { clusterMenuActions, type ClusterAction } from "../lib/clusterActions";
import {
  clusterOnlineRate,
  clusterTypeLabel,
  ourClusterTypeLabel,
  type ClusterSummary,
} from "../lib/clusterDisplay";
import { kubernetesVersionText } from "../lib/kubernetesVersion";

// Where a cluster's control plane runs: its node and address, or "managed"
// when no node of it is one (a Kingsoft KCE cluster's).
function ClusterControlPlane({ cluster, zh }: { cluster: ClusterSummary; zh: boolean }) {
  if (!cluster.controlPlanes) return <span className="muted">—</span>;
  if (cluster.controlPlanes.length === 0) {
    return <span className="cluster-control-plane muted">{bilingual(zh)("托管", "Managed")}</span>;
  }
  return (
    <span className="cluster-control-plane">
      {cluster.controlPlanes.map((node) => (
        <span key={node.name}>
          <strong>
            <NodeName node={{ metadata: { name: node.name }, spec: { displayName: node.displayName } }} />
          </strong>
          {node.address && <small>{node.address}</small>}
        </span>
      ))}
    </span>
  );
}

function ClusterActionMenu({
  cluster,
  open,
  pending,
  zh,
  onToggle,
  onAction,
}: {
  cluster: ClusterSummary;
  open: boolean;
  pending: boolean;
  zh: boolean;
  onToggle: () => void;
  onAction: (action: ClusterAction) => void;
}) {
  const label = bilingual(zh)("集群操作", "Cluster actions");
  return (
    <span
      className="cluster-actions"
      onClick={(event) => event.stopPropagation()}
      onKeyDown={(event) => event.stopPropagation()}
    >
      <button type="button" className="icon-button" title={label} aria-label={label} onClick={onToggle}>
        <MoreHorizontal size={16} />
      </button>
      {open && (
        <span className="cluster-action-menu">
          {clusterMenuActions(cluster, pending, zh).map((item) => (
            <button
              key={item.action}
              type="button"
              disabled={item.disabled}
              className={item.danger ? "danger" : undefined}
              title={item.title}
              onClick={() => onAction(item.action)}
            >
              {item.label}
            </button>
          ))}
        </span>
      )}
    </span>
  );
}

type RowActions = {
  adminMode: boolean;
  zh: boolean;
  // The cluster whose menu is open.
  actionClusterID?: string;
  actionPending: boolean;
  onSelectCluster: (id: string) => void;
  onToggleActionMenu: (id?: string) => void;
  onClusterAction: (cluster: ClusterSummary, action: ClusterAction) => void;
};

function ClusterNameCell({ cluster }: { cluster: ClusterSummary }) {
  return (
    <span className="cluster-management-name">
      <i>
        <CloudCog size={16} />
      </i>
      <span>
        <strong>{cluster.name}</strong>
        {cluster.name !== cluster.id && <code className="real-name">{cluster.id}</code>}
        {cluster.region && <small>{cluster.region}</small>}
      </span>
    </span>
  );
}

function ClusterNodeCounts({ cluster }: { cluster: ClusterSummary }) {
  const rate = clusterOnlineRate(cluster);
  return (
    <>
      <strong>{cluster.totalNodes}</strong>
      <span>{cluster.onlineNodes}</span>
      <span>{cluster.offlineNodes}</span>
      <span className="cluster-list-rate">
        <i>
          <b style={{ width: `${rate}%` }} />
        </i>
        <small>{rate}%</small>
      </span>
    </>
  );
}

function ClusterRow({
  cluster,
  adminMode,
  zh,
  actionClusterID,
  actionPending,
  onSelectCluster,
  onToggleActionMenu,
  onClusterAction,
}: RowActions & { cluster: ClusterSummary }) {
  const t = bilingual(zh);
  const menuOpen = actionClusterID === cluster.id;
  const openCluster = () => {
    onToggleActionMenu(undefined);
    onSelectCluster(cluster.id);
  };
  return (
    <div
      className="cluster-management-row"
      role="button"
      tabIndex={0}
      onClick={openCluster}
      onKeyDown={(event) => {
        if (event.key === "Enter" || event.key === " ") {
          event.preventDefault();
          openCluster();
        }
      }}
    >
      <ClusterNameCell cluster={cluster} />
      <span className="cluster-type-chip" title={clusterTypeLabel(cluster.type, zh)}>
        {ourClusterTypeLabel(cluster.clusterType, zh)}
        {cluster.agentNamespaceConflict && t(" · 命名空间冲突", " · Namespace conflict")}
      </span>
      <ClusterControlPlane cluster={cluster} zh={zh} />
      <span className="cluster-kubernetes-version">{kubernetesVersionText(cluster.kubernetes, zh)}</span>
      <ClusterNodeCounts cluster={cluster} />
      <ClusterStatus phase={cluster.phase} zh={zh} />
      {adminMode ? (
        <ClusterActionMenu
          cluster={cluster}
          open={menuOpen}
          pending={actionPending}
          zh={zh}
          onToggle={() => onToggleActionMenu(menuOpen ? undefined : cluster.id)}
          onAction={(action) => onClusterAction(cluster, action)}
        />
      ) : (
        <ChevronRight size={15} />
      )}
    </div>
  );
}

export function ClusterTable({
  clusters,
  loading,
  refreshing,
  typeFilterCount,
  phaseFilterCount,
  onOpenFilter,
  ...row
}: RowActions & {
  clusters: ClusterSummary[];
  loading: boolean;
  refreshing: boolean;
  typeFilterCount: number;
  phaseFilterCount: number;
  onOpenFilter: (key: string) => (event: MouseEvent<HTMLButtonElement>) => void;
}) {
  const t = bilingual(row.zh);
  return (
    <section
      className={`panel cluster-management-table-panel refreshable-region${refreshing ? " is-refreshing" : ""}`}
      aria-busy={refreshing}
    >
      <div className="cluster-management-table-head">
        <span>{t("集群名称", "Cluster")}</span>
        <ColumnFilterButton
          label={t("类型", "Type")}
          selectedCount={typeFilterCount}
          onClick={onOpenFilter("type")}
        />
        <span>{t("控制面", "Control plane")}</span>
        <span>Kubernetes</span>
        <span>{t("节点数", "Nodes")}</span>
        <span>{t("在线", "Online")}</span>
        <span>{t("离线", "Offline")}</span>
        <span>{t("在线率", "Rate")}</span>
        <ColumnFilterButton
          label={t("状态", "Status")}
          selectedCount={phaseFilterCount}
          onClick={onOpenFilter("phase")}
        />
        <span>{row.adminMode && t("操作", "Actions")}</span>
      </div>
      <div className="cluster-management-table-body">
        {loading && <div className="cluster-management-empty">{t("正在加载集群...", "Loading clusters...")}</div>}
        {!loading && clusters.length === 0 && (
          <div className="cluster-management-empty">{t("没有符合条件的集群", "No matching clusters")}</div>
        )}
        {!loading && clusters.map((cluster) => <ClusterRow key={cluster.id} cluster={cluster} {...row} />)}
      </div>
      <RefreshOverlay visible={refreshing} label={t("正在刷新集群列表", "Refreshing cluster list")} />
    </section>
  );
}

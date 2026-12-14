import type { MouseEvent } from "react";
import { ChevronRight, CloudCog, MoreHorizontal } from "lucide-react";
import { ColumnFilterButton, RefreshOverlay } from "../../components/shared";
import { NodeName } from "../components/NodeName";
import { clusterMenuActions, type ClusterAction } from "../lib/clusterActions";
import { kubernetesVersionText } from "../lib/kubernetesVersion";
import {
  ClusterStatus,
  clusterTypeLabel,
  ourClusterTypeLabel,
  type ClusterSummary,
} from "./ClusterDetail";

// Where a cluster's control plane runs: its node and address, or "managed"
// when no node of it is one (a Kingsoft KCE cluster's).
function ClusterControlPlane({
  cluster,
  zh,
}: {
  cluster: ClusterSummary;
  zh: boolean;
}) {
  if (!cluster.controlPlanes) return <span className="muted">—</span>;
  if (cluster.controlPlanes.length === 0) {
    return (
      <span className="cluster-control-plane muted">
        {zh ? "托管" : "Managed"}
      </span>
    );
  }
  return (
    <span className="cluster-control-plane">
      {cluster.controlPlanes.map((node) => (
        <span key={node.name}>
          <strong>
            <NodeName
              node={{
                metadata: { name: node.name },
                spec: { displayName: node.displayName },
              }}
            />
          </strong>
          {node.address && <small>{node.address}</small>}
        </span>
      ))}
    </span>
  );
}

export function ClusterTable({
  clusters,
  loading,
  refreshing,
  adminMode,
  zh,
  typeFilterCount,
  phaseFilterCount,
  actionClusterID,
  actionPending,
  onOpenFilter,
  onSelectCluster,
  onToggleActionMenu,
  onClusterAction,
}: {
  clusters: ClusterSummary[];
  loading: boolean;
  refreshing: boolean;
  adminMode: boolean;
  zh: boolean;
  typeFilterCount: number;
  phaseFilterCount: number;
  actionClusterID?: string;
  actionPending: boolean;
  onOpenFilter: (key: string) => (event: MouseEvent<HTMLButtonElement>) => void;
  onSelectCluster: (id: string) => void;
  onToggleActionMenu: (id?: string) => void;
  onClusterAction: (cluster: ClusterSummary, action: ClusterAction) => void;
}) {
  return (
    <section
      className={`panel cluster-management-table-panel refreshable-region${refreshing ? " is-refreshing" : ""}`}
      aria-busy={refreshing}
    >
      <div className="cluster-management-table-head">
        <span>{zh ? "集群名称" : "Cluster"}</span>
        <ColumnFilterButton
          label={zh ? "类型" : "Type"}
          selectedCount={typeFilterCount}
          onClick={onOpenFilter("type")}
        />
        <span>{zh ? "控制面" : "Control plane"}</span>
        <span>Kubernetes</span>
        <span>{zh ? "节点数" : "Nodes"}</span>
        <span>{zh ? "在线" : "Online"}</span>
        <span>{zh ? "离线" : "Offline"}</span>
        <span>{zh ? "在线率" : "Rate"}</span>
        <ColumnFilterButton
          label={zh ? "状态" : "Status"}
          selectedCount={phaseFilterCount}
          onClick={onOpenFilter("phase")}
        />
        <span>{adminMode ? (zh ? "操作" : "Actions") : ""}</span>
      </div>
      <div className="cluster-management-table-body">
        {loading ? (
          <div className="cluster-management-empty">
            {zh ? "正在加载集群..." : "Loading clusters..."}
          </div>
        ) : clusters.length === 0 ? (
          <div className="cluster-management-empty">
            {zh ? "没有符合条件的集群" : "No matching clusters"}
          </div>
        ) : (
          clusters.map((cluster) => {
            const rate = cluster.totalNodes
              ? Math.round((cluster.onlineNodes / cluster.totalNodes) * 100)
              : 0;
            const openCluster = () => {
              onToggleActionMenu(undefined);
              onSelectCluster(cluster.id);
            };
            return (
              <div
                key={cluster.id}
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
                <span className="cluster-management-name">
                  <i>
                    <CloudCog size={16} />
                  </i>
                  <span>
                    <strong>{cluster.name}</strong>
                    {cluster.name !== cluster.id && (
                      <code className="real-name">{cluster.id}</code>
                    )}
                    {cluster.region && <small>{cluster.region}</small>}
                  </span>
                </span>
                <span
                  className="cluster-type-chip"
                  title={clusterTypeLabel(cluster.type, zh)}
                >
                  {ourClusterTypeLabel(cluster.clusterType, zh)}
                  {cluster.agentNamespaceConflict &&
                    (zh ? " · 命名空间冲突" : " · Namespace conflict")}
                </span>
                <ClusterControlPlane cluster={cluster} zh={zh} />
                <span className="cluster-kubernetes-version">
                  {kubernetesVersionText(cluster.kubernetes, zh)}
                </span>
                <strong>{cluster.totalNodes}</strong>
                <span>{cluster.onlineNodes}</span>
                <span>{cluster.offlineNodes}</span>
                <span className="cluster-list-rate">
                  <i>
                    <b style={{ width: `${rate}%` }} />
                  </i>
                  <small>{rate}%</small>
                </span>
                <ClusterStatus phase={cluster.phase} zh={zh} />
                {adminMode ? (
                  <span
                    className="cluster-actions"
                    onClick={(event) => event.stopPropagation()}
                    onKeyDown={(event) => event.stopPropagation()}
                  >
                    <button
                      type="button"
                      className="icon-button"
                      title={zh ? "集群操作" : "Cluster actions"}
                      aria-label={zh ? "集群操作" : "Cluster actions"}
                      onClick={() =>
                        onToggleActionMenu(
                          actionClusterID === cluster.id ? undefined : cluster.id,
                        )
                      }
                    >
                      <MoreHorizontal size={16} />
                    </button>
                    {actionClusterID === cluster.id && (
                      <span className="cluster-action-menu">
                        {clusterMenuActions(cluster, actionPending, zh).map((item) => (
                          <button
                            key={item.action}
                            type="button"
                            disabled={item.disabled}
                            className={item.danger ? "danger" : undefined}
                            title={item.title}
                            onClick={() => onClusterAction(cluster, item.action)}
                          >
                            {item.label}
                          </button>
                        ))}
                      </span>
                    )}
                  </span>
                ) : (
                  <ChevronRight size={15} />
                )}
              </div>
            );
          })
        )}
      </div>
      <RefreshOverlay
        visible={refreshing}
        label={zh ? "正在刷新集群列表" : "Refreshing cluster list"}
      />
    </section>
  );
}

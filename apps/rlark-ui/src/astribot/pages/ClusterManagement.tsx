import { useEffect, useMemo, useState } from "react";
import type { Copy } from "../../i18n";
import type { CRDNode, NodeCategory } from "../../types";
import { useAutoRefresh } from "../../hooks";
import {
  getNodeCategories,
  getNodeDeviceModel,
  getNodeGPUModel,
  hasNodeCategory,
  isBusinessWorkerNode,
} from "../../utils/nodes";
import { controlPlanesOf } from "../lib/controlPlanes";
import { kubernetesVersionsOf } from "../lib/kubernetesVersion";
import { PageToolbar, Pagination, useColumnFilter } from "../../components/shared";
import { ColumnFilterPopover } from "../../components/ColumnFilterPopover";
import { useRobotPower } from "../components/useRobotPower";
import { clustersApi, nodesApi } from "../../backend";
import { clusterTypes } from "../api";
import type { ClusterAction } from "../lib/clusterActions";
import {
  ClusterDetail,
  clusterPhaseLabels,
  ourClusterTypeLabel,
  type ClusterSummary,
} from "./ClusterDetail";
import { ClusterActionConfirmDialog } from "./ClusterActionConfirmDialog";
import { ClusterTable } from "./ClusterTable";
import "./ClusterManagement.css";

function aggregateClusterNodes(
  cluster: ClusterSummary,
  nodes: CRDNode[],
  workerOnly = false,
): ClusterSummary {
  const clusterNodes = cluster.agentNamespaceConflict
    ? []
    : nodes.filter((node) => node.metadata.namespace === cluster.agentNamespace);
  const categories: Record<NodeCategory, number> = {
    cloud: 0,
    edge: 0,
    robot: 0,
    dev: 0,
    unknown: 0,
  };
  clusterNodes.forEach((node) =>
    getNodeCategories(node).forEach((category) => categories[category]++),
  );
  const inferredType =
    categories.cloud > 0 && categories.edge === 0 && categories.robot === 0
      ? "Cloud"
      : categories.cloud === 0 && (categories.edge > 0 || categories.robot > 0)
        ? "Embodied"
        : "Hybrid";
  const workerNodes = workerOnly
    ? clusterNodes.filter(isBusinessWorkerNode)
    : clusterNodes;
  const onlineNodes = workerNodes.filter(
    (node) => node.status?.phase === "Online",
  ).length;
  const totalNodes = workerNodes.length;
  const models = (category: NodeCategory) => [
    ...new Set(
      clusterNodes
        .filter((node) => hasNodeCategory(node, category))
        .map((node) =>
          category === "cloud"
            ? getNodeGPUModel(node)
            : getNodeDeviceModel(node),
        )
        .filter((value): value is string => Boolean(value)),
    ),
  ];
  return {
    ...cluster,
    type: cluster.type || inferredType,
    totalNodes,
    onlineNodes,
    offlineNodes: totalNodes - onlineNodes,
    cloudNodes: categories.cloud,
    embodiedNodes: categories.edge,
    robots: categories.robot,
    gpuModels: cluster.gpuModels ?? models("cloud"),
    robotModels: cluster.robotModels ?? models("robot"),
    runningJobs: clusterNodes.filter((node) =>
      Boolean(node.metadata.labels?.["rlark.io/embodied-task-name"]),
    ).length,
    controlPlanes: cluster.agentNamespaceConflict
      ? undefined
      : controlPlanesOf(nodes, cluster.agentNamespace),
    kubernetes: kubernetesVersionsOf(clusterNodes),
    region: cluster.region ?? "",
    location: cluster.location ?? "",
    description: cluster.description ?? "",
  };
}

function resolveDetailNodes(
  detail: ClusterSummary & { nodes?: CRDNode[] },
  resolvedNodes: CRDNode[],
  workerOnly: boolean,
): CRDNode[] {
  const fullNodes = detail.agentNamespaceConflict
    ? []
    : resolvedNodes.filter((node) => node.metadata.namespace === detail.agentNamespace);
  const fullNodeByKey = new Map(
    fullNodes.map((node) => [
      `${node.metadata.namespace ?? ""}/${node.metadata.name}`,
      node,
    ]),
  );
  const enrichedDetailNodes = (detail.nodes ?? []).map((node) => {
    const fullNode = fullNodeByKey.get(
      `${node.metadata.namespace ?? ""}/${node.metadata.name}`,
    );
    return fullNode
      ? {
          ...node,
          metadata: {
            ...node.metadata,
            labels: fullNode.metadata.labels,
            annotations: fullNode.metadata.annotations,
          },
        }
      : node;
  });
  const source = fullNodes.length > 0 ? fullNodes : enrichedDetailNodes;
  return workerOnly ? source.filter(isBusinessWorkerNode) : source;
}

export function ClusterManagementPage({
  copy: c,
  selectedClusterID,
  onSelectCluster,
  onSelectNode,
  workerOnly = false,
  adminMode = false,
}: {
  copy: Copy;
  selectedClusterID?: string;
  onSelectCluster: (id?: string) => void;
  onSelectNode: (name: string) => void;
  workerOnly?: boolean;
  adminMode?: boolean;
}) {
  const zh = c.nav.overview === "总览";
  const [clusters, setClusters] = useState<ClusterSummary[]>([]);
  const [detailNodes, setDetailNodes] = useState<CRDNode[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [query, setQuery] = useState("");
  const [phaseFilterValues, setPhaseFilterValues] = useState<string[]>([]);
  const [typeFilterValues, setTypeFilterValues] = useState<string[]>([]);
  // The robots chosen in a robot cluster's node list, by namespace/name.
  const [chosenRobotKeys, setChosenRobotKeys] = useState<Set<string>>(new Set());
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [actionClusterID, setActionClusterID] = useState<string>();
  const [confirmation, setConfirmation] = useState<{
    cluster: ClusterSummary;
    action: ClusterAction;
  }>();
  const [actionPending, setActionPending] = useState(false);
  const [error, setError] = useState("");
  const { openKey, anchorRect, openFor, close } = useColumnFilter();
  const robotPower = useRobotPower(zh, () => fetchClusters(false));

  const fetchClusters = async (isInitial = true) => {
    if (isInitial) setLoading(true);
    try {
      const [resolvedNodes, rawClusters] = await Promise.all([
        nodesApi.list(),
        clustersApi.list<ClusterSummary>(),
      ]);
      setError("");
      let resolvedClusters = rawClusters.map((cluster) =>
        aggregateClusterNodes(cluster, resolvedNodes, workerOnly),
      );
      if (!adminMode) {
        resolvedClusters = resolvedClusters.filter(
          (cluster) => cluster.phase !== "Delisted",
        );
      }

      if (selectedClusterID) {
        try {
          const detail = await clustersApi.get<
            ClusterSummary & { nodes?: CRDNode[] }
          >(selectedClusterID);
          if (!detail) throw new Error("cluster not found");
          setDetailNodes(resolveDetailNodes(detail, resolvedNodes, workerOnly));
          if (!resolvedClusters.some((cluster) => cluster.id === detail.id)) {
            resolvedClusters = [
              aggregateClusterNodes(detail, resolvedNodes, workerOnly),
              ...resolvedClusters,
            ];
          }
        } catch {
          setDetailNodes([]);
        }
      } else {
        setDetailNodes([]);
      }
      setClusters(resolvedClusters);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setLoading(false);
    }
  };

  useAutoRefresh(fetchClusters, 10000, [selectedClusterID, adminMode]);

  const handleClusterAction = (
    cluster: ClusterSummary,
    action: ClusterAction,
  ) => {
    setError("");
    setActionClusterID(undefined);
    setConfirmation({ cluster, action });
  };

  const confirmClusterAction = async () => {
    if (!confirmation) return;
    const { cluster, action } = confirmation;
    setActionPending(true);
    setError("");
    try {
      if (action === "delete") {
        await clustersApi.remove(cluster.id);
        if (selectedClusterID === cluster.id) onSelectCluster(undefined);
      } else {
        await clustersApi.lifecycle(cluster.id, action);
      }
      await fetchClusters(false);
      setConfirmation(undefined);
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setActionPending(false);
    }
  };

  const handleRefresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await fetchClusters(false);
    } finally {
      setRefreshing(false);
    }
  };

  const filteredClusters = useMemo(() => {
    const normalized = query.trim().toLowerCase();
    return clusters.filter((cluster) => {
      const searchable =
        `${cluster.name} ${cluster.id} ${cluster.type} ${ourClusterTypeLabel(cluster.clusterType, zh)} ${cluster.region} ${cluster.location}`.toLowerCase();
      const phaseHit =
        phaseFilterValues.length === 0 ||
        phaseFilterValues.includes(cluster.phase);
      const typeHit =
        typeFilterValues.length === 0 ||
        typeFilterValues.includes(cluster.clusterType ?? "none");
      return (
        (!normalized || searchable.includes(normalized)) && phaseHit && typeHit
      );
    });
  }, [clusters, phaseFilterValues, typeFilterValues, query, zh]);

  const totalPages = Math.max(1, Math.ceil(filteredClusters.length / pageSize));
  const currentPage = Math.min(page, totalPages);
  const pagedClusters = filteredClusters.slice(
    (currentPage - 1) * pageSize,
    currentPage * pageSize,
  );
  useEffect(
    () => setPage(1),
    [pageSize, phaseFilterValues, typeFilterValues, query],
  );
  useEffect(() => setChosenRobotKeys(new Set()), [selectedClusterID]);

  const selectedCluster = selectedClusterID
    ? clusters.find((cluster) => cluster.id === selectedClusterID)
    : undefined;

  if (selectedClusterID && selectedCluster) {
    return (
      <ClusterDetail
        cluster={selectedCluster}
        clusters={clusters}
        nodes={detailNodes}
        copy={c}
        zh={zh}
        adminMode={adminMode}
        error={error}
        refreshing={refreshing}
        chosenRobotKeys={chosenRobotKeys}
        onError={setError}
        onChosenRobotKeys={setChosenRobotKeys}
        robotPower={robotPower}
        onBack={() => onSelectCluster()}
        onSelectNode={onSelectNode}
        onRefresh={handleRefresh}
        onReload={() => fetchClusters(false)}
      />
    );
  }

  return (
    <div className="page-content resource-page cluster-management-page">
      <div className="section-heading">
        <div>
          <span className="eyebrow">
            {zh ? "资源纳管" : "Resource management"}
          </span>
          <h2>{zh ? "集群管理" : "Cluster Management"}</h2>
          <p>
            {zh
              ? "查看集群运行状态和节点规模，点击集群进入资源详情。"
              : "Review cluster health and capacity, then open a cluster for details."}
          </p>
        </div>
      </div>
      <PageToolbar
        placeholder={
          zh
            ? "搜索集群名称、类型或区域..."
            : "Search cluster, type or region..."
        }
        value={query}
        onChange={setQuery}
        count={filteredClusters.length}
        copy={c}
        onRefresh={handleRefresh}
        refreshing={refreshing}
      />
      {error && (
        <div className="cert-error" style={{ marginBottom: 12 }}>
          {error}
        </div>
      )}
      <ClusterTable
        clusters={pagedClusters}
        loading={loading}
        refreshing={refreshing}
        adminMode={adminMode}
        zh={zh}
        typeFilterCount={typeFilterValues.length}
        phaseFilterCount={phaseFilterValues.length}
        actionClusterID={actionClusterID}
        actionPending={actionPending}
        onOpenFilter={openFor}
        onSelectCluster={onSelectCluster}
        onToggleActionMenu={setActionClusterID}
        onClusterAction={handleClusterAction}
      />
      {confirmation && (
        <ClusterActionConfirmDialog
          cluster={confirmation.cluster}
          action={confirmation.action}
          zh={zh}
          pending={actionPending}
          error={error}
          onClose={() => setConfirmation(undefined)}
          onConfirm={confirmClusterAction}
        />
      )}
      {openKey === "type" && (
        <ColumnFilterPopover
          label={zh ? "类型" : "Type"}
          options={[
            ...clusterTypes.map((type) => ({
              value: type.value,
              label: zh ? type.zh : type.en,
            })),
            { value: "none", label: zh ? "未分类" : "No type" },
          ]}
          selected={typeFilterValues}
          onChange={setTypeFilterValues}
          anchorRect={anchorRect}
          onClose={close}
          zh={zh}
        />
      )}
      {openKey === "phase" && (
        <ColumnFilterPopover
          label={zh ? "状态" : "Status"}
          options={Object.entries(clusterPhaseLabels).map(
            ([value, [zhLabel, enLabel]]) => ({
              value,
              label: zh ? zhLabel : enLabel,
            }),
          )}
          selected={phaseFilterValues}
          onChange={setPhaseFilterValues}
          anchorRect={anchorRect}
          onClose={close}
          zh={zh}
        />
      )}
      <Pagination
        page={currentPage}
        pageSize={pageSize}
        total={filteredClusters.length}
        onPageChange={setPage}
        onPageSizeChange={setPageSize}
        zh={zh}
      />
    </div>
  );
}

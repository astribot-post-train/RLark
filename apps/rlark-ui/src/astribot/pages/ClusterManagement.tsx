import { useCallback, useEffect, useState } from "react";
import type { Copy } from "../../i18n";
import { ColumnFilterPopover } from "../../components/ColumnFilterPopover";
import { PageToolbar, Pagination, useColumnFilter } from "../../components/shared";
import { useRobotPower } from "../components/useRobotPower";
import { bilingual } from "../i18n";
import { clusterPhaseLabels } from "../lib/clusterDisplay";
import { clusterTypes } from "../lib/clusterType";
import { ClusterActionConfirmDialog } from "./ClusterActionConfirmDialog";
import { ClusterDetail } from "./ClusterDetail";
import {
  ClusterInfraSummary,
  ClusterInfraTable,
  formatClusterPhase,
} from "./ClusterInfraSummary";
import { useClusterFilters } from "./useClusterFilters";
import { useClusterLifecycle } from "./useClusterLifecycle";
import { useManagedClusters } from "./useManagedClusters";
import "./ClusterManagement.css";

function ClusterFilterPopover({
  columnFilter: { openKey, anchorRect, close },
  filters,
  zh,
}: {
  columnFilter: ReturnType<typeof useColumnFilter>;
  filters: ReturnType<typeof useClusterFilters>;
  zh: boolean;
}) {
  const t = bilingual(zh);
  const popover = { anchorRect, onClose: close, zh };
  if (openKey === "type") {
    return (
      <ColumnFilterPopover
        {...popover}
        label={t("类型", "Type")}
        options={[
          ...clusterTypes.map((type) => ({ value: type.value, label: t(...type.label) })),
          { value: "none", label: t("未分类", "No type") },
        ]}
        selected={filters.types}
        onChange={filters.setTypes}
      />
    );
  }
  if (openKey === "phase") {
    return (
      <ColumnFilterPopover
        {...popover}
        label={t("状态", "Status")}
        options={Object.keys(clusterPhaseLabels).map((value) => ({
          value,
          label: formatClusterPhase(value, zh),
        }))}
        selected={filters.phases}
        onChange={filters.setPhases}
      />
    );
  }
  return null;
}

function ClusterListHeading({
  zh,
  clusterCount,
  storageCount,
  registryCount,
}: {
  zh: boolean;
  clusterCount: number;
  storageCount?: number;
  registryCount?: number;
}) {
  const t = bilingual(zh);
  const parts = [t(`${clusterCount} 个集群`, `${clusterCount} clusters`)];
  if (storageCount !== undefined) {
    parts.push(t(`${storageCount} 个存储类`, `${storageCount} storage classes`));
  }
  if (registryCount !== undefined) {
    parts.push(t(`${registryCount} 个镜像仓库`, `${registryCount} image registries`));
  }
  return (
    <div className="cluster-infra-head">
      <div>
        <h2>{t("集群与基础设施", "Clusters & Infrastructure")}</h2>
        <p>{t(`实时纳管 ${parts.join("、")}`, `Managing ${parts.join(", ")}`)}</p>
      </div>
    </div>
  );
}

interface ClusterListProps {
  copy: Copy;
  zh: boolean;
  adminMode: boolean;
  clusterCount: number;
  filters: ReturnType<typeof useClusterFilters>;
  lifecycle: ReturnType<typeof useClusterLifecycle>;
  loading: boolean;
  refreshing: boolean;
  error: string;
  onRefresh: () => Promise<void>;
  onSelectCluster: (id?: string) => void;
}

function ClusterList({
  copy: c, zh, adminMode, clusterCount, filters, lifecycle, loading, refreshing, error, onRefresh, onSelectCluster,
}: ClusterListProps) {
  const t = bilingual(zh);
  const columnFilter = useColumnFilter();
  const { asked } = lifecycle;
  const [infraCounts, setInfraCounts] = useState<{ storage?: number; registries?: number }>({});
  const [summaryRefresh, setSummaryRefresh] = useState(0);
  const handleCountsChange = useCallback((next: { storage?: number; registries?: number }) => {
    setInfraCounts((prev) => ({ ...prev, ...next }));
  }, []);
  const handleRefresh = async () => {
    setSummaryRefresh((count) => count + 1);
    await onRefresh();
  };
  return (
    <div className="page-content resource-page cluster-management-page">
      <ClusterListHeading
        zh={zh}
        clusterCount={clusterCount}
        storageCount={infraCounts.storage}
        registryCount={adminMode ? infraCounts.registries : undefined}
      />
      <PageToolbar
        placeholder={t("搜索集群名称、类型或区域...", "Search cluster, type or region...")}
        value={filters.query}
        onChange={filters.setQuery}
        count={filters.total}
        copy={c}
        onRefresh={handleRefresh}
        refreshing={refreshing}
      />
      {error && <div className="cert-error" style={{ marginBottom: 12 }}>{error}</div>}
      <ClusterInfraTable
        clusters={filters.shown}
        loading={loading}
        refreshing={refreshing}
        adminMode={adminMode}
        zh={zh}
        typeFilterCount={filters.types.length}
        phaseFilterCount={filters.phases.length}
        actionClusterID={lifecycle.openMenuID}
        actionPending={lifecycle.pending}
        onOpenFilter={columnFilter.openFor}
        onSelectCluster={onSelectCluster}
        onToggleActionMenu={lifecycle.setOpenMenuID}
        onClusterAction={lifecycle.ask}
      />
      {asked && (
        <ClusterActionConfirmDialog
          {...asked}
          zh={zh}
          pending={lifecycle.pending}
          error={lifecycle.error}
          onClose={lifecycle.cancel}
          onConfirm={() => lifecycle.confirm(asked.cluster, asked.action)}
        />
      )}
      <ClusterFilterPopover columnFilter={columnFilter} filters={filters} zh={zh} />
      <Pagination
        page={filters.page}
        pageSize={filters.pageSize}
        total={filters.total}
        onPageChange={filters.setPage}
        onPageSizeChange={filters.setPageSize}
        zh={zh}
      />
      <ClusterInfraSummary
        adminMode={adminMode}
        zh={zh}
        refreshToken={summaryRefresh}
        onCountsChange={handleCountsChange}
      />
    </div>
  );
}

interface ClusterManagementPageProps {
  copy: Copy;
  selectedClusterID?: string;
  onSelectCluster: (id?: string) => void;
  onSelectNode: (name: string) => void;
  workerOnly?: boolean;
  adminMode?: boolean;
}

// The refresh button's read: one at a time, shown while it runs.
function useManualRefresh(reload: () => Promise<void>) {
  const [refreshing, setRefreshing] = useState(false);
  const refresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    await reload();
    setRefreshing(false);
  };
  return { refreshing, refresh };
}

export function ClusterManagementPage({
  copy: c, selectedClusterID, onSelectCluster, onSelectNode, workerOnly = false, adminMode = false,
}: ClusterManagementPageProps) {
  const zh = c.nav.overview === "总览";
  const { clusters, selectedCluster, selectedNodes, loading, error, reload } =
    useManagedClusters({ selectedClusterID, workerOnly, adminMode });
  const filters = useClusterFilters(clusters, zh);
  const lifecycle = useClusterLifecycle({
    reload,
    onDeleted: (id) => {
      if (selectedClusterID === id) onSelectCluster(undefined);
    },
  });
  const robotPower = useRobotPower(zh, reload);
  const { refreshing, refresh } = useManualRefresh(reload);
  // The robots chosen in a robot cluster's node list, by namespace/name.
  const [chosenRobotKeys, setChosenRobotKeys] = useState<Set<string>>(new Set());
  useEffect(() => setChosenRobotKeys(new Set()), [selectedClusterID]);

  if (!selectedCluster) {
    return (
      <ClusterList
        copy={c}
        zh={zh}
        adminMode={adminMode}
        clusterCount={clusters.length}
        filters={filters}
        lifecycle={lifecycle}
        loading={loading}
        refreshing={refreshing}
        error={error}
        onRefresh={refresh}
        onSelectCluster={onSelectCluster}
      />
    );
  }
  return (
    <ClusterDetail
      cluster={selectedCluster}
      clusters={clusters}
      nodes={selectedNodes}
      copy={c}
      zh={zh}
      adminMode={adminMode}
      error={error}
      refreshing={refreshing}
      chosenRobotKeys={chosenRobotKeys}
      onChosenRobotKeys={setChosenRobotKeys}
      robotPower={robotPower}
      onBack={() => onSelectCluster()}
      onSelectNode={onSelectNode}
      onRefresh={refresh}
      onReload={reload}
    />
  );
}

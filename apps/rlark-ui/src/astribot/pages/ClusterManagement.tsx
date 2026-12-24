import { useEffect, useState } from "react";
import type { Copy } from "../../i18n";
import { ColumnFilterPopover } from "../../components/ColumnFilterPopover";
import { PageToolbar, Pagination, useColumnFilter } from "../../components/shared";
import { useRobotPower } from "../components/useRobotPower";
import { bilingual } from "../i18n";
import { clusterPhaseLabels } from "../lib/clusterDisplay";
import { clusterTypes } from "../lib/clusterType";
import { ClusterActionConfirmDialog } from "./ClusterActionConfirmDialog";
import { ClusterDetail } from "./ClusterDetail";
import { ClusterTable } from "./ClusterTable";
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
        options={Object.entries(clusterPhaseLabels).map(([value, label]) => ({ value, label: t(...label) }))}
        selected={filters.phases}
        onChange={filters.setPhases}
      />
    );
  }
  return null;
}

function ClusterListHeading({ zh }: { zh: boolean }) {
  const t = bilingual(zh);
  return (
    <div className="section-heading">
      <div>
        <span className="eyebrow">{t("资源纳管", "Resource management")}</span>
        <h2>{t("集群管理", "Cluster Management")}</h2>
        <p>
          {t(
            "查看集群运行状态和节点规模，点击集群进入资源详情。",
            "Review cluster health and capacity, then open a cluster for details.",
          )}
        </p>
      </div>
    </div>
  );
}

interface ClusterListProps {
  copy: Copy;
  zh: boolean;
  adminMode: boolean;
  filters: ReturnType<typeof useClusterFilters>;
  lifecycle: ReturnType<typeof useClusterLifecycle>;
  loading: boolean;
  refreshing: boolean;
  error: string;
  onRefresh: () => Promise<void>;
  onSelectCluster: (id?: string) => void;
}

function ClusterList({
  copy: c, zh, adminMode, filters, lifecycle, loading, refreshing, error, onRefresh, onSelectCluster,
}: ClusterListProps) {
  const t = bilingual(zh);
  const columnFilter = useColumnFilter();
  const { asked } = lifecycle;
  return (
    <div className="page-content resource-page cluster-management-page">
      <ClusterListHeading zh={zh} />
      <PageToolbar
        placeholder={t("搜索集群名称、类型或区域...", "Search cluster, type or region...")}
        value={filters.query}
        onChange={filters.setQuery}
        count={filters.total}
        copy={c}
        onRefresh={onRefresh}
        refreshing={refreshing}
      />
      {error && <div className="cert-error" style={{ marginBottom: 12 }}>{error}</div>}
      <ClusterTable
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

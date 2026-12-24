import { useEffect, useMemo, useRef, useState } from "react";
import { ChevronRight, LayoutGrid } from "lucide-react";
import { hasAuthSession } from "../../api";
import { ColumnFilterPopover } from "../../components/ColumnFilterPopover";
import { ColumnFilterButton, PageToolbar, Pagination, RefreshOverlay, useColumnFilter } from "../../components/shared";
import type { Phase } from "../../data";
import type { Copy } from "../../i18n";
import type { ClusterSummary, CRDNode } from "../../types";
import { getNodeAllLabels } from "../../utils/nodeVisibility";
import { nodeWorkloadKey, type NodeWorkload } from "../../utils/nodeWorkloads";
import { bilingual } from "../i18n";
import { nodeLabel } from "../lib/displayName";
import type { Machine } from "../lib/machine";
import { machineLANKey } from "../lib/machineLAN";
import { nodeLinkHealth, nodeNetworkKey as nodeKey, type NodeNetworkDisplay } from "../lib/nodeNetwork";
import { removalOutcome, removalStageProgress } from "../lib/nodeRemoval";
import { isControlPlaneLabels } from "../lib/nodeRole";
import { heldByVendor } from "../lib/robotPower";
import { ClusterName } from "./ClusterName";
import { NodeName } from "./NodeName";
import { NodeNetworkAddresses } from "./NodeNetworkAddresses";
import { NodeAdminActions, NodeResourceLines, NodeStatusCell, NodeTypeList, type AdminActions } from "./NodeResourceRow";
import { useRemovalProgress } from "./removalProgressContext";
import { RobotHolderBar } from "./RobotHolderSwitch";
import {
  namespaceOf, phaseOf, useNodeBrowserFilters, type CategoryFilter, type CategoryTab, type NodeBrowserFilters,
} from "./useNodeBrowserFilters";
import { useNodeNetworks } from "./useNodeNetworks";
import { useRobotMachines } from "./useRobotMachines";
import { RemoveNodeDialog } from "../pages/RemoveNodeDialog";
import "./NodeResourceBrowser.css";
import "./nodeNetwork.css";
import "./controlPlaneBadge.css";

function useRemovalSync(clusters: ClusterSummary[], nodes: CRDNode[], onRefresh?: () => void | Promise<void>) {
  const { registerClusters, registerNodes, entries, completionRevision, openDrawer } = useRemovalProgress();
  const clusterIDs = useMemo(() => clusters.map((cluster) => cluster.id), [clusters]);
  const lastCompletionRevision = useRef(0);

  useEffect(() => {
    registerClusters(clusterIDs);
    for (const cluster of clusters) {
      // Management Node CR metadata.uid is not the member Kubernetes Node UID a NodeOperation names,
      // so operations match by name, creation time and age instead.
      registerNodes(cluster.id, nodes
        .filter((node) => node.metadata.namespace === cluster.agentNamespace)
        .map((node) => ({ name: node.metadata.name, creationTimestamp: node.metadata.creationTimestamp })));
    }
  }, [clusterIDs, clusters, nodes, registerClusters, registerNodes]);
  useEffect(() => {
    if (completionRevision && completionRevision !== lastCompletionRevision.current) {
      lastCompletionRevision.current = completionRevision;
      void onRefresh?.();
    }
  }, [completionRevision, onRefresh]);

  const activeRemovals = entries.filter((entry) => clusterIDs.includes(entry.clusterID) && (!entry.operation || removalOutcome(entry.operation) === "active"));
  return { activeRemovals, openDrawer };
}

function NodeTableSummary({
  label, total, online, selectable, allPageSelected, selectedCount, zh,
  onTogglePage, onClearSelection,
}: {
  label?: string; total: number; online: number; selectable: boolean; allPageSelected: boolean;
  selectedCount: number; zh: boolean;
  onTogglePage: () => void; onClearSelection?: () => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="node-resource-table-summary">
      <div>
        <strong>{label}</strong>
        <small>{total} {t("个节点", "nodes")} · {online} {t("在线", "online")}</small>
      </div>
      {selectable ? (
        <div className="node-batch-selection-actions">
          <label className="node-batch-select-all">
            <input type="checkbox" checked={allPageSelected} onChange={onTogglePage} />
            {t("全选当前页", "Select this page")}
          </label>
          <button type="button" className="plain-button" onClick={onClearSelection} disabled={!selectedCount}>{t("取消选择", "Clear selection")}</button>
        </div>
      ) : <span>{t("点击节点查看详情", "Select a node for details")}</span>}
    </div>
  );
}

type NodeResourceBrowserProps = AdminActions & {
  nodes: CRDNode[];
  // What the cluster column shows each node's namespace as.
  clusters: ClusterSummary[];
  nodeWorkloads?: Record<string, NodeWorkload>;
  copy: Copy;
  onSelectNode: (name: string) => void;
  onRefresh?: () => void | Promise<void>;
  refreshing?: boolean;
  initialCategory?: CategoryFilter;
  initialQuery?: string;
  selectedNodeKeys?: Set<string>;
  onSelectionChange?: (keys: Set<string>) => void;
  onClearSelection?: () => void;
};

function NodeCategoryTabs({ tabs, category, counts, zh, onSelect }: {
  tabs: CategoryTab[];
  category: CategoryFilter;
  counts: Record<CategoryFilter, number>;
  zh: boolean;
  onSelect: (value: CategoryFilter) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="node-category-tabs" role="tablist" aria-label={t("节点类型", "Node types")}>
      {tabs.map(({ value, label, icon: Icon }) => (
        <button key={value} type="button" role="tab" aria-selected={category === value}
          className={`node-category-tab cat-${value}${category === value ? " active" : ""}`} onClick={() => onSelect(value)}>
          <span className="node-category-tab-icon"><Icon size={16} /></span>
          <span>{label}</span>
          <b>{counts[value]}</b>
        </button>
      ))}
    </div>
  );
}

function NodeResourceTable({
  browser, clusters, nodeNetworks, lan, holderMachines, nodeWorkloads, rowClass, selectable, selectedNodeKeys,
  onChoose, onSelectNode, onRemove, admin, c, zh, openFor,
}: {
  browser: NodeBrowserFilters;
  clusters: ClusterSummary[];
  nodeNetworks: Record<string, NodeNetworkDisplay>;
  lan: Record<string, string>;
  holderMachines: Record<string, Machine>;
  nodeWorkloads: Record<string, NodeWorkload>;
  rowClass: string;
  selectable: boolean;
  selectedNodeKeys?: Set<string>;
  onChoose: (keys: string[], on: boolean) => void;
  onSelectNode: (name: string) => void;
  onRemove: (node: CRDNode) => void;
  admin: AdminActions;
  c: Copy;
  zh: boolean;
  openFor: ReturnType<typeof useColumnFilter>["openFor"];
}) {
  const { pagedNodes, filters, columnFilters, clusterOf, locationOf } = browser;
  const [offlineInfoKey, setOfflineInfoKey] = useState<string | null>(null);
  const t = bilingual(zh);
  return (
    <div className="node-resource-table">
      <div className={`node-resource-table-head${rowClass}`}>
        {selectable && <span aria-label={t("选择", "Select")} />}
        <span>{t("节点名称", "Node")}</span>
        {filters.map((filter) => (
          <ColumnFilterButton key={filter.key} label={filter.label} selectedCount={columnFilters[filter.key].length} onClick={openFor(filter.key)} />
        ))}
        <span>{t("节点 IP", "Node IP")}</span>
        <span>{t("资源与空闲", "Resources")}</span>
        <span>{t("任务", "Task")}</span>
        <span>{admin.onToggleScheduling ? t("调度管理", "Scheduling") : ""}</span>
      </div>
      <div className="node-resource-table-body">
        {pagedNodes.map((node) => {
          const key = nodeKey(node);
          const cluster = clusterOf(node);
          return (
            <NodeRow
              key={key} node={node} c={c} zh={zh} clusters={clusters} clusterID={cluster?.id ?? ""} location={locationOf(node) || "—"}
              network={nodeNetworks[key]} lan={lan[machineLANKey(cluster?.id ?? "", node.metadata.name)]}
              machine={holderMachines[node.metadata.name]} workload={nodeWorkloads[nodeWorkloadKey(node)]} rowClass={rowClass}
              onCheck={selectable ? (on) => onChoose([key], on) : undefined} selected={selectedNodeKeys?.has(key) ?? false}
              offlineInfoOpen={offlineInfoKey === key} onToggleOfflineInfo={() => setOfflineInfoKey(offlineInfoKey === key ? null : key)}
              onSelectNode={onSelectNode} onRemove={() => onRemove(node)} admin={admin}
            />
          );
        })}
        {pagedNodes.length === 0 && (
          <div className="node-resource-empty">
            <LayoutGrid size={22} />
            <strong>{t("没有符合条件的节点", "No matching nodes")}</strong>
            <small>{t("尝试切换分类或清除筛选条件", "Try another category or filter")}</small>
          </div>
        )}
      </div>
    </div>
  );
}

export function NodeResourceBrowser({
  nodes, clusters, nodeWorkloads = {}, copy: c, onSelectNode, onRefresh, refreshing,
  initialCategory = "all", initialQuery = "", selectedNodeKeys, onSelectionChange, onClearSelection,
  ...admin
}: NodeResourceBrowserProps) {
  const zh = c.nav.overview === "总览";
  const t = bilingual(zh);
  const nodeNetworks = useNodeNetworks(nodes);
  const { activeRemovals, openDrawer } = useRemovalSync(clusters, nodes, onRefresh);
  const [removingNode, setRemovingNode] = useState<CRDNode | null>(null);
  const { openKey, anchorRect, openFor, close } = useColumnFilter();
  const browser = useNodeBrowserFilters({ nodes, clusters, nodeWorkloads, nodeNetworks, c, zh, initialCategory, initialQuery });
  const { pagedNodes } = browser;
  // Operators and viewers open this page too; IAM refuses them the Machines and records every refusal.
  const { machines: holderMachines, lan } = useRobotMachines(hasAuthSession("admin") && nodes.length > 0, true);
  const onlineCount = browser.filteredNodes.filter((node) => node.status?.phase === "Online").length;
  const selectable = Boolean(selectedNodeKeys && onSelectionChange);
  const pagedKeys = pagedNodes.map(nodeKey);
  const allPageSelected = pagedKeys.length > 0 && pagedKeys.every((key) => selectedNodeKeys?.has(key));
  const choose = (keys: string[], on: boolean) => {
    const next = new Set(selectedNodeKeys);
    keys.forEach((key) => (on ? next.add(key) : next.delete(key)));
    onSelectionChange?.(next);
  };
  const openFilter = browser.filters.find((filter) => filter.key === openKey);
  const rowClass = `${admin.onToggleScheduling ? " has-admin-actions" : ""}${selectable ? " has-selection" : ""}`;

  return (
    <>
      <div className="node-resource-browser">
        <NodeCategoryTabs tabs={browser.tabs} category={browser.category} counts={browser.categoryCounts} zh={zh} onSelect={browser.setCategory} />
        <PageToolbar
          placeholder={t("搜索节点名称、集群、IP 或任务名称...", "Search node, cluster, IP or task...")}
          value={browser.query} onChange={browser.setQuery} count={browser.filteredNodes.length} copy={c} onRefresh={onRefresh} refreshing={refreshing}
        />
        <section className={`panel node-resource-table-panel refreshable-region${refreshing ? " is-refreshing" : ""}`} aria-busy={refreshing}>
          {activeRemovals.length > 0 && (
            <div className="node-removal-banner">
              <span className="node-removal-banner-dot" />
              <span>{t(`正在删除 ${activeRemovals.length} 个节点`, `Removing ${activeRemovals.length} ${activeRemovals.length === 1 ? "node" : "nodes"}`)}</span>
              <button type="button" className="plain-button" onClick={() => openDrawer(activeRemovals[0].clusterID, activeRemovals[0].nodeName)}>
                {t("查看任务", "View tasks")}
              </button>
            </div>
          )}
          <NodeTableSummary
            label={browser.tabs.find((tab) => tab.value === browser.category)?.label} total={browser.filteredNodes.length} online={onlineCount}
            selectable={selectable} allPageSelected={allPageSelected} selectedCount={selectedNodeKeys?.size ?? 0} zh={zh}
            onTogglePage={() => choose(pagedKeys, !allPageSelected)} onClearSelection={onClearSelection}
          />
          {selectable && selectedNodeKeys && <RobotHolderBar nodes={browser.filteredNodes} chosen={selectedNodeKeys} zh={zh} onChoose={choose} />}
          <NodeResourceTable
            browser={browser} clusters={clusters}
            nodeNetworks={nodeNetworks} lan={lan} holderMachines={holderMachines} nodeWorkloads={nodeWorkloads}
            rowClass={rowClass} selectable={selectable} selectedNodeKeys={selectedNodeKeys} onChoose={choose}
            onSelectNode={onSelectNode} onRemove={setRemovingNode} admin={admin} c={c} zh={zh} openFor={openFor}
          />
          <RefreshOverlay visible={!!refreshing} label={t("正在刷新全部节点", "Refreshing all nodes")} />
        </section>
        <Pagination
          page={browser.currentPage} pageSize={browser.pageSize} total={browser.filteredNodes.length}
          onPageChange={browser.setPage} onPageSizeChange={browser.setPageSize} zh={zh}
        />
        {openFilter && (
          <ColumnFilterPopover
            label={openFilter.label} options={openFilter.options} selected={browser.columnFilters[openFilter.key]}
            onChange={(selected) => browser.setColumnFilters((cur) => ({ ...cur, [openFilter.key]: selected }))}
            anchorRect={anchorRect} onClose={close} zh={zh}
          />
        )}
      </div>
      {removingNode && <RemoveNodeDialog zh={zh} node={removingNode} onClose={() => setRemovingNode(null)} />}
    </>
  );
}

function NodeRow({
  node, c, zh, clusters, clusterID, location, network, lan, machine, workload, rowClass, onCheck, selected, offlineInfoOpen,
  onToggleOfflineInfo, onSelectNode, onRemove, admin,
}: {
  node: CRDNode; c: Copy; zh: boolean; clusters: ClusterSummary[]; clusterID: string; location: string;
  network?: NodeNetworkDisplay; lan?: string; machine?: Machine; workload?: NodeWorkload;
  rowClass: string; onCheck?: (on: boolean) => void; selected: boolean; offlineInfoOpen: boolean;
  onToggleOfflineInfo: () => void; onSelectNode: (name: string) => void; onRemove: () => void; admin: AdminActions;
}) {
  const t = bilingual(zh);
  const { entryFor } = useRemovalProgress();
  const name = node.metadata.name;
  const phase = phaseOf(node) as Phase;
  const removalEntry = clusterID ? entryFor(clusterID, name) : undefined;
  const removal = removalEntry && (removalEntry.operation ? removalOutcome(removalEntry.operation) : "active");
  const removalStage = removalEntry?.operation?.status?.stage;
  const jobCount = workload?.jobs.length ?? 0;
  const controlPlane = isControlPlaneLabels(getNodeAllLabels(node));
  const linkDown = network?.site && nodeLinkHealth(network.site) === "down";
  return (
    <div className={`node-resource-row${rowClass}${selected ? " selected" : ""}${linkDown ? " link-down" : ""}`}>
      {onCheck && (
        <span className="node-batch-checkbox">
          <input type="checkbox" checked={selected} aria-label={`${t("选择节点", "Select node")} ${nodeLabel(node)}`}
            onClick={(event) => event.stopPropagation()} onChange={() => onCheck(!selected)} />
        </span>
      )}
      <button
        type="button" className="node-row-primary node-detail-link"
        aria-label={`${t("查看节点", "View node")} ${nodeLabel(node)}`} onClick={() => onSelectNode(name)}
      >
        <span className={`node-status-ring ${phase.toLowerCase()}`} />
        <strong className="node-row-name"><NodeName node={node} /></strong>
        {controlPlane && (
          <span className="control-plane-badge" title={t("这台是所在集群的控制面", "This node is its cluster's control plane")}>{t("控制面", "Control plane")}</span>
        )}
      </button>
      <NodeTypeList node={node} zh={zh} />
      <NodeStatusCell
        node={node} c={c} zh={zh} phase={phase} machine={machine} network={network}
        removal={removal} removalStage={removalStage} offlineInfoOpen={offlineInfoOpen} onToggleOfflineInfo={onToggleOfflineInfo}
      />
      <span className="node-row-meta" title={namespaceOf(node) || "—"}>
        <ClusterName clusters={clusters} namespace={namespaceOf(node) || "—"} stacked />
      </span>
      <span className="node-row-location" title={location}>{location}</span>
      <NodeNetworkAddresses node={node} network={network} lan={lan} zh={zh} />
      <NodeResourceLines node={node} zh={zh} />
      <span className="node-row-task" title={workload?.jobs.join(t("、", ", ")) ?? ""}>
        <i className={`embodied-task-dot ${jobCount ? "active" : "idle"}`} />
        {jobCount ? t(`${jobCount} 个任务 · ${workload?.workers ?? 0} 个 Worker`, `${jobCount} jobs · ${workload?.workers ?? 0} workers`) : t("无", "None")}
      </span>
      {!admin.onToggleScheduling ? (
        <ChevronRight size={15} className="node-row-chevron" />
      ) : heldByVendor(node) ? (
        <span className="node-scheduling-actions"><span className="node-scheduling-state">{t("归厂商使用", "Vendor's")}</span></span>
      ) : (
        <NodeAdminActions
          node={node} zh={zh} clusterID={clusterID} removal={removal} controlPlane={controlPlane}
          onRemove={onRemove} admin={admin} onToggleScheduling={admin.onToggleScheduling}
        />
      )}
      {removal === "active" && (
        <span className="node-row-removal-progress" aria-label={t("删除进度", "Removal progress")}>
          <i style={{ width: `${removalStageProgress(removalStage)}%` }} />
        </span>
      )}
    </div>
  );
}

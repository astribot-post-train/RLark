import { useState } from "react";
import { hasAuthSession } from "../../api";
import { ColumnFilterPopover } from "../../components/ColumnFilterPopover";
import { PageToolbar, Pagination, RefreshOverlay, useColumnFilter } from "../../components/shared";
import type { Copy } from "../../i18n";
import type { ClusterSummary, CRDNode } from "../../types";
import type { NodeWorkload } from "../../utils/nodeWorkloads";
import { bilingual } from "../i18n";
import { nodeNetworkKey as nodeKey } from "../lib/nodeNetwork";
import type { AdminActions } from "./NodeAdminActions";
import { NodeResourceTable } from "./NodeResourceTable";
import type { NodeRowSources } from "./NodeResourceRow";
import { RobotHolderBar } from "./RobotHolderSwitch";
import type { RemovalEntry } from "./removalProgressContext";
import { useNodeBrowserFilters, type CategoryFilter, type CategoryTab, type NodeBrowserFilters } from "./useNodeBrowserFilters";
import { useNodeNetworks } from "./useNodeNetworks";
import { useRemovalSync } from "./useRemovalSync";
import { useRobotMachines } from "./useRobotMachines";
import { RemoveNodeDialog } from "../pages/RemoveNodeDialog";
import "./NodeResourceBrowser.css";
import "./nodeNetwork.css";
import "./controlPlaneBadge.css";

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

// What the filters leave, and the choice of the whole page where the page selects nodes.
function NodeTableSummary({ browser, selection, onClearSelection, zh }: {
  browser: NodeBrowserFilters; selection: NodeRowSources["selection"]; onClearSelection?: () => void; zh: boolean;
}) {
  const t = bilingual(zh);
  const { filteredNodes, pagedNodes, tabs, category } = browser;
  const onlineCount = filteredNodes.filter((node) => node.status?.phase === "Online").length;
  const pagedKeys = pagedNodes.map(nodeKey);
  const allPageSelected = pagedKeys.length > 0 && pagedKeys.every((key) => selection?.keys.has(key));
  return (
    <div className="node-resource-table-summary">
      <div>
        <strong>{tabs.find((tab) => tab.value === category)?.label}</strong>
        <small>{filteredNodes.length} {t("个节点", "nodes")} · {onlineCount} {t("在线", "online")}</small>
      </div>
      {selection ? (
        <div className="node-batch-selection-actions">
          <label className="node-batch-select-all">
            <input type="checkbox" checked={allPageSelected} onChange={() => selection.choose(pagedKeys, !allPageSelected)} />
            {t("全选当前页", "Select this page")}
          </label>
          <button type="button" className="plain-button" onClick={onClearSelection} disabled={!selection.keys.size}>{t("取消选择", "Clear selection")}</button>
        </div>
      ) : <span>{t("点击节点查看详情", "Select a node for details")}</span>}
    </div>
  );
}

function RemovalBanner({ removals, onOpen, zh }: { removals: RemovalEntry[]; onOpen: (clusterID: string, nodeName: string) => void; zh: boolean }) {
  const t = bilingual(zh);
  const [first] = removals;
  if (!first) return null;
  return (
    <div className="node-removal-banner">
      <span className="node-removal-banner-dot" />
      <span>{t(`正在删除 ${removals.length} 个节点`, `Removing ${removals.length} ${removals.length === 1 ? "node" : "nodes"}`)}</span>
      <button type="button" className="plain-button" onClick={() => onOpen(first.clusterID, first.nodeName)}>
        {t("查看任务", "View tasks")}
      </button>
    </div>
  );
}

interface NodeResourceBrowserProps {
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
  // An administrator's row actions, on the page that offers them.
  admin?: AdminActions;
}

export function NodeResourceBrowser({
  nodes, clusters, nodeWorkloads = {}, copy: c, onSelectNode, onRefresh, refreshing,
  initialCategory = "all", initialQuery = "", selectedNodeKeys, onSelectionChange, onClearSelection, admin,
}: NodeResourceBrowserProps) {
  const zh = c.nav.overview === "总览";
  const t = bilingual(zh);
  const nodeNetworks = useNodeNetworks(nodes);
  const { activeRemovals, openDrawer } = useRemovalSync(clusters, nodes, onRefresh);
  const [removingNode, setRemovingNode] = useState<CRDNode | null>(null);
  const { openKey, anchorRect, openFor, close } = useColumnFilter();
  const browser = useNodeBrowserFilters({ nodes, clusters, nodeWorkloads, nodeNetworks, c, zh, initialCategory, initialQuery });
  // Operators and viewers open this page too; IAM refuses them the Machines and records every refusal.
  const { machines, lan } = useRobotMachines(hasAuthSession("admin") && nodes.length > 0, true);
  const selection = selectedNodeKeys && onSelectionChange && {
    keys: selectedNodeKeys,
    choose: (keys: string[], on: boolean) => {
      const next = new Set(selectedNodeKeys);
      keys.forEach((key) => (on ? next.add(key) : next.delete(key)));
      onSelectionChange(next);
    },
  };
  const openFilter = browser.filters.find((filter) => filter.key === openKey);
  const rowSources: NodeRowSources = {
    c, zh, clusters, networks: nodeNetworks, workloads: nodeWorkloads, machines, lan, selection, admin, onSelectNode, onRemove: setRemovingNode,
  };

  return (
    <>
      <div className="node-resource-browser">
        <NodeCategoryTabs tabs={browser.tabs} category={browser.category} counts={browser.categoryCounts} zh={zh} onSelect={browser.setCategory} />
        <PageToolbar
          placeholder={t("搜索节点名称、集群、IP 或任务名称...", "Search node, cluster, IP or task...")}
          value={browser.query} onChange={browser.setQuery} count={browser.filteredNodes.length} copy={c} onRefresh={onRefresh} refreshing={refreshing}
        />
        <section className={`panel node-resource-table-panel refreshable-region${refreshing ? " is-refreshing" : ""}`} aria-busy={refreshing}>
          <RemovalBanner removals={activeRemovals} onOpen={openDrawer} zh={zh} />
          <NodeTableSummary browser={browser} selection={selection} onClearSelection={onClearSelection} zh={zh} />
          {selection && <RobotHolderBar nodes={browser.filteredNodes} chosen={selection.keys} zh={zh} onChoose={selection.choose} />}
          <NodeResourceTable browser={browser} sources={rowSources} openFor={openFor} />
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

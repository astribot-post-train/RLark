import { useState } from "react";
import { LayoutGrid } from "lucide-react";
import { ColumnFilterButton, type useColumnFilter } from "../../components/shared";
import { bilingual } from "../i18n";
import { nodeNetworkKey } from "../lib/nodeNetwork";
import { NodeRow, type NodeRowSources } from "./NodeResourceRow";
import type { NodeBrowserFilters } from "./useNodeBrowserFilters";

// The nodes of the page the filters leave, under the columns' heads and their filters.
export function NodeResourceTable({ browser, sources, openFor }: {
  browser: NodeBrowserFilters;
  sources: NodeRowSources;
  openFor: ReturnType<typeof useColumnFilter>["openFor"];
}) {
  const { pagedNodes, filters, columnFilters, clusterOf, locationOf } = browser;
  const { admin, selection, zh } = sources;
  // The node whose offline note is open: one at a time.
  const [offlineInfoKey, setOfflineInfoKey] = useState<string | null>(null);
  const t = bilingual(zh);
  const columnsClass = `${admin.onToggleScheduling ? " has-admin-actions" : ""}${selection ? " has-selection" : ""}`;
  return (
    <div className="node-resource-table">
      <div className={`node-resource-table-head${columnsClass}`}>
        {selection && <span aria-label={t("选择", "Select")} />}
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
          const key = nodeNetworkKey(node);
          return (
            <NodeRow
              key={key} node={node} clusterID={clusterOf(node)?.id ?? ""} location={locationOf(node) || "—"}
              columnsClass={columnsClass} sources={sources}
              offlineInfoOpen={offlineInfoKey === key} onToggleOfflineInfo={() => setOfflineInfoKey(offlineInfoKey === key ? null : key)}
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

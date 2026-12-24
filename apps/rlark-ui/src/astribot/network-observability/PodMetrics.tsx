import type { ReactNode } from "react";
import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";
import { KpiTiles } from "./KpiTiles";
import { PathDetail } from "./PathDetail";
import { PathTable } from "./PathTable";
import { PathFilters, ScopeBar } from "./ScopeControls";
import type { derivePodMetricsView } from "./podMetricsView";
import type { useNetworkObservability } from "./useNetworkObservability";

type Network = ReturnType<typeof useNetworkObservability>;
type PodMetricsView = ReturnType<typeof derivePodMetricsView>;

// The paths of the chosen scope: search and filters, the table, and its pages.
function PathsPanel({ lang, network, view, searchText, onSearch }: {
  lang: Lang;
  network: Network;
  view: PodMetricsView;
  searchText: string;
  onSearch: (text: string) => void;
}) {
  const t = bilingual(lang === "zh");
  const { controller, state, hasPreviousPage } = network;
  const items = view.filteredTableItems;
  const hasNextPage = Boolean(state.paths?.nextCursor);
  return (
    <section className="netobs-panel" aria-labelledby="netobs-paths-heading">
      <div className="netobs-panel-head">
        <div className="netobs-panel-title">
          <h2 id="netobs-paths-heading">{t("Pod 路径指标", "Pod Path Metrics")}</h2>
          <span className="netobs-pill netobs-mono">{state.paths ? `${items.length} / ${state.paths.total}` : "0"}</span>
        </div>
        <PathFilters
          tableQuery={state.tableQuery} nodes={view.nodes} lang={lang}
          searchText={searchText} onSearch={onSearch} onQuery={network.query}
        />
      </div>
      <PathTable
        items={items} state={state} lang={lang} clusterNameById={view.clusterNameById}
        onSort={network.sort} onSelect={(pathId) => void controller.selectPath(pathId)}
      />
      {items.length === 0 && (
        <p className="netobs-empty-state">
          {state.loading ? t("正在加载路径列表…", "Loading paths…") : t("当前筛选条件没有匹配路径。", "No paths match the current filters.")}
        </p>
      )}
      {(hasPreviousPage || hasNextPage) && (
        <div className="netobs-pagination">
          <button type="button" className="netobs-btn" disabled={!hasPreviousPage} onClick={network.previousPage}>
            {t("上一页", "Previous")}
          </button>
          <button type="button" className="netobs-btn" disabled={!hasNextPage} onClick={network.nextPage}>
            {t("下一页", "Next")}
          </button>
        </div>
      )}
    </section>
  );
}

// What is measured between Pods: the scope it is read for, its totals, the paths and the chosen one's detail.
export function PodMetrics({ lang, network, view, searchText, onSearch, backToGlobal }: Parameters<typeof PathsPanel>[0] & {
  backToGlobal: ReactNode;
}) {
  const { controller, state } = network;
  const { cluster } = state.scope;
  return (
    <>
      <ScopeBar
        state={state} lang={lang} clusters={view.clusters} nodes={view.nodes}
        clusterName={view.clusterNameById.get(cluster) ?? cluster}
        nodeName={view.selectedNodeLabel} backToGlobal={backToGlobal} onScope={network.syncScope}
        onOverlay={(layer) => controller.toggleOverlay(layer)}
      />
      <KpiTiles
        state={state} lang={lang} clusterCount={view.clusters.length}
        onLocateAnomaly={() => network.locateAnomaly(view.anomalousPaths)}
      />
      <PathsPanel lang={lang} network={network} view={view} searchText={searchText} onSearch={onSearch} />
      {view.selectedPath && (
        <PathDetail
          lang={lang} selectedPath={view.selectedPath}
          samples={state.samples?.pathId === state.selectedPathId ? state.samples : null}
          overlays={state.overlays} serverTime={state.overview?.serverTime} rangeSeconds={state.rangeSeconds}
          onRange={(range) => void controller.setRangeSeconds(range)}
        />
      )}
    </>
  );
}

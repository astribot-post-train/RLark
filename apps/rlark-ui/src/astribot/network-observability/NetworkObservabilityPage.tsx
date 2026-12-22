import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import {
  networkObservabilityApi,
  type NetworkNodeRef,
  type NetworkPathSummary,
  type NetworkPathsSort,
} from "../../api";
import { nodesApi } from "../../backend";
import type { Lang } from "../../i18n";
import { bilingual } from "../i18n";
import {
  NetworkObservabilityController,
  type NetworkObservabilityState,
  type NetworkTableQuery,
} from "../lib/networkController";
import { isAnomalousPath } from "../lib/networkObservability";
import {
  buildNetworkObservabilityPath,
  parseNetworkObservabilityScope,
  type NetworkObservabilityScope,
} from "../../utils/route";
import { withWebBase } from "../lib/webBase";
import { StationTelemetry } from "../pages/network-observability/StationTelemetry";
import { shouldShowRegistryFallback } from "../pages/network-observability/model";
import { KpiTiles } from "./KpiTiles";
import { PageHeader, PathFilters, ScopeBar } from "./NetworkObservabilityViews";
import { PathDetail } from "./PathDetail";
import { PathTable } from "./PathTable";

// The page's controller and its address: a scope change is pushed to the URL and back/forward follows it; a new
// scope, filter or sort starts paging over from the first page.
function useNetworkObservability() {
  const [cursorHistory, setCursorHistory] = useState<string[]>([]);
  const [controller] = useState(() =>
    new NetworkObservabilityController({ api: networkObservabilityApi, initialScope: parseNetworkObservabilityScope() }),
  );
  const [state, setState] = useState<NetworkObservabilityState>(() => controller.getState());

  useEffect(() => {
    const unsubscribe = controller.subscribe(setState);
    controller.start();
    const handlePopState = () => {
      const parsed = parseNetworkObservabilityScope(window.location.search);
      const current = controller.getState().scope;
      if (parsed.cluster !== current.cluster || parsed.node !== current.node) {
        setCursorHistory([]);
        void controller.setScope(parsed);
      }
    };
    window.addEventListener("popstate", handlePopState);
    return () => {
      window.removeEventListener("popstate", handlePopState);
      unsubscribe();
      controller.stop();
    };
  }, [controller]);

  const syncScope = (nextScope: NetworkObservabilityScope, pathId?: string) => {
    const nextPath = withWebBase(buildNetworkObservabilityPath(nextScope));
    if (window.location.pathname + window.location.search !== nextPath) {
      window.history.pushState({}, "", nextPath);
    }
    setCursorHistory([]);
    void controller.setScope(nextScope, pathId);
  };
  const query = (patch: Partial<NetworkTableQuery>) => {
    setCursorHistory([]);
    void controller.setTableQuery(patch);
  };
  const sort = (column: NetworkPathsSort) =>
    query({ sort: column, order: state.tableQuery.sort === column && state.tableQuery.order === "asc" ? "desc" : "asc" });
  const nextPage = () => {
    setCursorHistory((prev) => [...prev, state.tableQuery.cursor]);
    void controller.setTableQuery({ cursor: state.paths!.nextCursor! });
  };
  const previousPage = () => {
    setCursorHistory((prev) => prev.slice(0, -1));
    void controller.setTableQuery({ cursor: cursorHistory[cursorHistory.length - 1] });
  };
  return { controller, state, syncScope, query, sort, nextPage, previousPage, hasPreviousPage: cursorHistory.length > 0 };
}

function useRegistryNodeName(enabled: boolean, uid: string): string {
  const [resolved, setResolved] = useState<{ uid: string; name: string }>();
  useEffect(() => {
    if (!enabled || !uid) return;
    let current = true;
    void nodesApi.list().then((records) => {
      const name = records.find((node) => node.metadata?.uid === uid)?.metadata?.name;
      if (current && name) setResolved({ uid, name });
    }).catch(() => undefined);
    return () => { current = false; };
  }, [enabled, uid]);
  return resolved?.uid === uid ? resolved.name : uid;
}

function PodPathUnavailableView({
  zh, paused, cluster, node, backToGlobal, onRetry,
}: {
  zh: boolean; paused: boolean; cluster: string; node: string; backToGlobal: ReactNode; onRetry: () => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="page-content resource-page network-observability-page">
      <header className="netobs-head">
        <div className="netobs-title-group"><h1>{t("网络观测", "Network Observability")}</h1></div>
      </header>
      <StationTelemetry zh={zh} paused={paused} cluster={cluster} node={node} />
      <section className="netobs-scope-bar" aria-label={t("Pod 路径指标", "Pod Path Metrics")}>
        <span role="status">{t("Pod 路径指标接口未启用", "The Pod path metrics API is disabled")}</span>
        <div className="netobs-scope-controls">
          {backToGlobal}
          <button type="button" className="netobs-btn" onClick={onRetry}>{t("重试路径指标", "Retry path metrics")}</button>
        </div>
      </section>
    </div>
  );
}

function derivePodMetricsView(state: NetworkObservabilityState, searchText: string) {
  const overview = state.overview;
  const coverage = overview?.coverage ?? null;
  const clusters = overview?.clusters ?? [];
  const nodes = overview?.nodes ?? [];
  const snapshotPaths = overview?.paths ?? [];
  const tableItems = state.paths?.items ?? [];
  const clusterNameById = new Map(clusters.map((item) => [item.id, item.name || item.id]));
  const keyword = searchText.trim().toLowerCase();
  const words = (end: NetworkNodeRef) => [end.name, end.uid, end.clusterId, clusterNameById.get(end.clusterId) ?? ""];
  const filteredTableItems = keyword
    ? tableItems.filter((item) => [item.pathId, ...words(item.source), ...words(item.destination)].join(" ").toLowerCase().includes(keyword))
    : tableItems;
  const selectedPath: NetworkPathSummary | null = state.selectedPathId
    ? (tableItems.find((item) => item.pathId === state.selectedPathId)
      ?? snapshotPaths.find((item) => item.pathId === state.selectedPathId) ?? null)
    : null;
  const anomalousPaths = snapshotPaths.filter(isAnomalousPath).sort((left, right) => left.pathId.localeCompare(right.pathId));
  const hasPodMetrics = Boolean(coverage?.configuredProbes || coverage?.expectedBusinessPaths || state.paths?.total || state.selectedPathId);
  const selectedNodeLabel = state.scope.node ? (nodes.find((item) => item.uid === state.scope.node)?.name ?? state.scope.node) : "";
  return { overview, coverage, clusters, nodes, clusterNameById, filteredTableItems, selectedPath, anomalousPaths, hasPodMetrics, selectedNodeLabel };
}

// The paths of the chosen scope: search and filters, the table, and its pages.
function PathsPanel({ lang, network, view, searchText, onSearch }: {
  lang: Lang;
  network: ReturnType<typeof useNetworkObservability>;
  view: ReturnType<typeof derivePodMetricsView>;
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

export function NetworkObservabilityPage({ lang }: { lang: Lang }) {
  const zh = lang === "zh";
  const t = bilingual(zh);
  const [searchText, setSearchText] = useState("");
  const [showEmptyPodMetrics, setShowEmptyPodMetrics] = useState(false);
  const anomalyCursorRef = useRef(0);
  const network = useNetworkObservability();
  const { controller, state, syncScope } = network;
  const podPathUnavailable = shouldShowRegistryFallback({ disabled: state.disabled, errorStatus: state.error?.status ?? null });
  const fallbackNode = useRegistryNodeName(podPathUnavailable, state.scope.node);
  const view = useMemo(() => derivePodMetricsView(state, searchText), [state, searchText]);
  const scoped = Boolean(state.scope.cluster || state.scope.node);
  const showPodMetrics = view.hasPodMetrics || showEmptyPodMetrics;

  const handleLocateAnomaly = () => {
    if (view.anomalousPaths.length === 0) return;
    const target = view.anomalousPaths[anomalyCursorRef.current++ % view.anomalousPaths.length];
    if (scoped) void controller.selectPath(target.pathId);
    else syncScope({ cluster: target.source.clusterId, node: "" }, target.pathId);
  };
  const backToGlobal = scoped && (
    <button type="button" className="netobs-btn" onClick={() => syncScope({ cluster: "", node: "" })}>
      {t("返回全局", "Back to Global")}
    </button>
  );

  if (podPathUnavailable) {
    return (
      <PodPathUnavailableView
        zh={zh} paused={state.hidden} cluster={state.scope.cluster} node={fallbackNode}
        backToGlobal={backToGlobal} onRetry={() => void controller.retryAfterDisabled()}
      />
    );
  }

  return (
    <div className="page-content resource-page network-observability-page">
      <PageHeader state={state} lang={lang} onPause={() => controller.setPaused(!state.paused)} onRefresh={() => void controller.refreshNow()} />
      <StationTelemetry zh={zh} paused={state.paused || state.hidden} cluster={state.scope.cluster} node={view.selectedNodeLabel} />
      {!view.hasPodMetrics && (
        <button type="button" className="netobs-panel station-pod-unconfigured" aria-expanded={showPodMetrics} onClick={() => setShowEmptyPodMetrics((open) => !open)}>
          <strong>{t("Pod 路径指标", "Pod path metrics")}</strong>
          <span>{view.coverage ? t("尚未配置 Pod 路径探测或业务采集", "Pod probes and business collection are unconfigured") : t("暂无 Pod 路径快照", "No Pod path snapshot")}</span>
        </button>
      )}
      {showPodMetrics && (
        <>
          <ScopeBar
            state={state} lang={lang} clusters={view.clusters} nodes={view.nodes}
            clusterName={state.scope.cluster && (view.clusterNameById.get(state.scope.cluster) ?? state.scope.cluster)}
            nodeName={view.selectedNodeLabel} backToGlobal={backToGlobal} onScope={syncScope}
            onOverlay={(layer) => controller.toggleOverlay(layer)}
          />
          <KpiTiles state={state} lang={lang} clusterCount={view.clusters.length} onLocateAnomaly={handleLocateAnomaly} />
          <PathsPanel lang={lang} network={network} view={view} searchText={searchText} onSearch={setSearchText} />
          {view.selectedPath && (
            <PathDetail
              lang={lang} selectedPath={view.selectedPath}
              samples={state.samples?.pathId === state.selectedPathId ? state.samples : null}
              overlays={state.overlays} serverTime={view.overview?.serverTime} rangeSeconds={state.rangeSeconds}
              onRange={(range) => void controller.setRangeSeconds(range)}
            />
          )}
        </>
      )}
    </div>
  );
}

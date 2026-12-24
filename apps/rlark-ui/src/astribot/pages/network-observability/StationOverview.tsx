import { Search } from "lucide-react";
import { useMemo, useState } from "react";
import { bilingual } from "../../i18n";
import {
  buildStationOverview,
  stationNodeRoutes,
  type stationClusterLabels,
  type StationNodeRoute,
} from "../../lib/stationOverview";
import type { StationTrends } from "../../lib/stationTrends";
import { ProbeReading } from "./ProbeReading";
import type { StationNodeSelection } from "./stationMap";
import { RouteDirectionDetail } from "./StationRouteDetail";
import "./station-overview.css";

const pageSize = 12;

type OverviewData = ReturnType<typeof buildStationOverview>;
type ClusterLabels = ReturnType<typeof stationClusterLabels>;
type OverviewMember = OverviewData["scoped"][number];

type Props = {
  data: OverviewData;
  labels: ClusterLabels;
  trends: StationTrends | undefined;
  trendNow: number;
  entry: StationNodeSelection;
  zh: boolean;
  loading: boolean;
  paused: boolean;
};

function RouteFiltersBar({
  sourceSites,
  activeSite,
  source,
  sourceOptions,
  clusters,
  activeCluster,
  query,
  labels,
  zh,
  onSiteChange,
  onSourceChange,
  onClusterChange,
  onQueryChange,
}: {
  sourceSites: string[];
  activeSite: string;
  source?: OverviewMember;
  sourceOptions: OverviewMember[];
  clusters: string[];
  activeCluster: string;
  query: string;
  labels: ClusterLabels;
  zh: boolean;
  onSiteChange: (site: string) => void;
  onSourceChange: (id: string) => void;
  onClusterChange: (id: string) => void;
  onQueryChange: (value: string) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="station-route-filters">
      <label>
        {t("来源站点", "Source site")}
        <select value={activeSite} onChange={(event) => onSiteChange(event.target.value)}>
          <option value="">{t("全部站点", "All sites")}</option>
          {sourceSites.map((site) => (
            <option key={site} value={site}>
              {labels.site(site)}
            </option>
          ))}
        </select>
      </label>
      <label>
        {t("来源节点", "Source node")}
        <select
          value={source?.id ?? ""}
          disabled={!source}
          onChange={(event) => onSourceChange(event.target.value)}
        >
          {!source && <option value="">—</option>}
          {sourceOptions.map((member) => (
            <option key={member.id} value={member.id}>
              {member.node} ({labels.cluster(member.cluster)})
            </option>
          ))}
        </select>
      </label>
      <label>
        {t("目标集群", "Destination cluster")}
        <select value={activeCluster} onChange={(event) => onClusterChange(event.target.value)}>
          <option value="">{t("全部集群", "All clusters")}</option>
          {clusters.map((id) => (
            <option key={id} value={id}>
              {labels.cluster(id)}
            </option>
          ))}
        </select>
      </label>
      <label>
        {t("目标节点", "Destination node")}
        <span className="station-search">
          <Search size={15} aria-hidden="true" />
          <input
            type="search"
            value={query}
            placeholder={t("搜索节点或集群", "Search nodes or clusters")}
            onChange={(event) => onQueryChange(event.target.value)}
          />
        </span>
      </label>
    </div>
  );
}

function DestinationList({
  visible,
  selected,
  labels,
  loading,
  currentPage,
  lastPage,
  zh,
  onPick,
  onPage,
}: {
  visible: StationNodeRoute[];
  selected?: StationNodeRoute;
  labels: ClusterLabels;
  loading: boolean;
  currentPage: number;
  lastPage: number;
  zh: boolean;
  onPick: (id: string) => void;
  onPage: (page: number) => void;
}) {
  const t = bilingual(zh);
  const emptyText = loading
    ? t("加载 Station 上报…", "Loading Station reports…")
    : t("没有匹配的目标节点", "No matching destinations");
  return (
    <section className="station-peer-list" aria-label={t("目标节点列表", "Destination nodes")}>
      <header>
        <strong>{t("目标节点", "Destinations")}</strong>
        <small>HTTP RTT</small>
      </header>
      {visible.map(({ target, probe: path }) => (
        <button
          type="button"
          key={target.id}
          aria-pressed={selected?.target.id === target.id}
          onClick={() => onPick(target.id)}
        >
          <span>
            <strong>{target.node}</strong>
            <small>{labels.cluster(target.cluster)}</small>
          </span>
          <ProbeReading path={path} zh={zh} />
        </button>
      ))}
      {!visible.length && (
        <p className="station-empty-row" role="status">
          {emptyText}
        </p>
      )}
      {lastPage > 0 && (
        <div className="netobs-pagination">
          <button
            type="button"
            className="netobs-btn"
            disabled={!currentPage}
            onClick={() => onPage(currentPage - 1)}
          >
            {t("上一页", "Previous")}
          </button>
          <span>
            {currentPage + 1} / {lastPage + 1}
          </span>
          <button
            type="button"
            className="netobs-btn"
            disabled={currentPage >= lastPage}
            onClick={() => onPage(currentPage + 1)}
          >
            {t("下一页", "Next")}
          </button>
        </div>
      )}
    </section>
  );
}

// The pair of nodes shown and the lists it is picked from. A choice that the data or another filter no longer holds
// falls back to the first that fits.
function useRouteSelection(data: OverviewData, labels: ClusterLabels, entry: StationNodeSelection) {
  const [sourceID, setSourceID] = useState(entry.source ?? "");
  const [sourceSite, setSourceSite] = useState(entry.site ?? "");
  const [clusterID, setClusterID] = useState("");
  const [query, setQuery] = useState("");
  const [page, setPage] = useState<number>();
  const [targetID, setTargetID] = useState(entry.target ?? "");
  const [reversed, setReversed] = useState(entry.reverse ?? false);

  const sourceSites = [...new Set(data.scoped.map(({ site }) => site))];
  const activeSite = sourceSites.includes(sourceSite) ? sourceSite : "";
  const inSite = (member: OverviewMember) => !activeSite || member.site === activeSite;
  const sourceOptions = data.scoped.filter(inSite);
  const source =
    sourceOptions.find((member) => member.id === sourceID) ??
    data.sources.find(inSite) ??
    sourceOptions[0];

  const routes = useMemo(() => (source ? stationNodeRoutes(data, source) : []), [data, source]);
  const clusters = [...new Set(routes.map(({ target }) => target.cluster))];
  const activeCluster = clusters.includes(clusterID) ? clusterID : "";
  const search = query.trim().toLowerCase();
  const matching = routes.filter(
    ({ target }) =>
      (!activeCluster || target.cluster === activeCluster) &&
      `${target.id} ${labels.cluster(target.cluster)}`.toLowerCase().includes(search),
  );
  const selected =
    matching.find(({ target }) => target.id === targetID) ??
    matching.find(({ probe, kind }) => probe || kind === "relay" || kind === "direct") ??
    matching[0];

  // A map drill-down may select a pair beyond the first page of the peer list.
  const selectedPage = selected ? Math.floor(matching.indexOf(selected) / pageSize) : 0;
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1);
  const currentPage = Math.min(page ?? selectedPage, lastPage);

  const directionSource = reversed ? selected?.target : source;
  const direction = useMemo(() => {
    if (!reversed || !selected || !source) return selected;
    return stationNodeRoutes(data, selected.target).find(({ target }) => target.id === source.id);
  }, [data, reversed, selected, source]);

  const pickTarget = (id: string) => {
    setTargetID(id);
    setReversed(false);
  };
  const resetTarget = () => {
    pickTarget("");
    setPage(0);
  };
  const thenResetTarget =
    (change: (value: string) => void) =>
    (value: string) => {
      change(value);
      resetTarget();
    };

  return {
    filters: {
      sourceSites,
      activeSite,
      source,
      sourceOptions,
      clusters,
      activeCluster,
      query,
      onSiteChange: thenResetTarget((site) => {
        setSourceSite(site);
        setSourceID("");
      }),
      onSourceChange: thenResetTarget(setSourceID),
      onClusterChange: thenResetTarget(setClusterID),
      onQueryChange: thenResetTarget(setQuery),
    },
    destinations: {
      visible: matching.slice(currentPage * pageSize, (currentPage + 1) * pageSize),
      selected,
      currentPage,
      lastPage,
      onPick: pickTarget,
      onPage: setPage,
    },
    reversed,
    toggleReverse: () => setReversed(!reversed),
    directionSource,
    direction,
  };
}

export function StationOverview({
  data,
  labels,
  trends,
  trendNow,
  entry,
  zh,
  loading,
  paused,
}: Props) {
  const { filters, destinations, reversed, toggleReverse, directionSource, direction } =
    useRouteSelection(data, labels, entry);
  return (
    <div className="station-overview">
      <RouteFiltersBar {...filters} labels={labels} zh={zh} />
      <div className="station-node-workspace">
        <DestinationList {...destinations} labels={labels} loading={loading} zh={zh} />
        {directionSource && direction && (
          <RouteDirectionDetail
            directionSource={directionSource}
            direction={direction}
            labels={labels}
            reversed={reversed}
            trends={trends}
            trendNow={trendNow}
            paused={paused}
            zh={zh}
            onToggleReverse={toggleReverse}
          />
        )}
      </div>
    </div>
  );
}

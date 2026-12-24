import { Search } from "lucide-react";
import { useMemo, useState, type ChangeEvent } from "react";
import { bilingual } from "../../i18n";
import {
  buildStationOverview,
  stationNodeRoutes,
  type stationClusterLabels,
  type StationMember,
  type StationNodeRoute,
} from "../../lib/stationOverview";
import type { StationTrends } from "../../lib/stationTrends";
import { ProbeReading } from "./ProbeReading";
import type { StationNodeSelection } from "./StationMap";
import { RouteDirectionDetail } from "./StationRouteDetail";
import "./station-overview.css";

const pageSize = 12;

type OverviewData = ReturnType<typeof buildStationOverview>;
type ClusterLabels = ReturnType<typeof stationClusterLabels>;
type RouteChoice = { site: string; sourceID: string; clusterID: string; query: string };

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

function LabelledSelect({
  label,
  options,
  ...select
}: {
  label: string;
  options: [value: string, text: string][];
  value: string;
  disabled?: boolean;
  onChange: (event: ChangeEvent<HTMLSelectElement>) => void;
}) {
  return (
    <label>
      {label}
      <select {...select}>
        {options.map(([id, text]) => (
          <option key={id} value={id}>
            {text}
          </option>
        ))}
      </select>
    </label>
  );
}

function RouteFiltersBar({
  filters: { sourceSites, activeSite, source, sourceOptions, clusters, activeCluster, query },
  labels,
  zh,
  onChange,
}: {
  filters: ReturnType<typeof useRouteFilters>;
  labels: ClusterLabels;
  zh: boolean;
  onChange: (change: Partial<RouteChoice>) => void;
}) {
  const t = bilingual(zh);
  const nameOf = (member: StationMember) => `${member.node} (${labels.cluster(member.cluster)})`;
  return (
    <div className="station-route-filters">
      <LabelledSelect
        label={t("来源站点", "Source site")}
        value={activeSite}
        options={[
          ["", t("全部站点", "All sites")],
          ...sourceSites.map((site): [string, string] => [site, labels.site(site)]),
        ]}
        onChange={(event) => onChange({ site: event.target.value, sourceID: "" })}
      />
      <LabelledSelect
        label={t("来源节点", "Source node")}
        value={source?.id ?? ""}
        disabled={!source}
        options={
          source ? sourceOptions.map((member) => [member.id, nameOf(member)]) : [["", "—"]]
        }
        onChange={(event) => onChange({ sourceID: event.target.value })}
      />
      <LabelledSelect
        label={t("目标集群", "Destination cluster")}
        value={activeCluster}
        options={[
          ["", t("全部集群", "All clusters")],
          ...clusters.map((id): [string, string] => [id, labels.cluster(id)]),
        ]}
        onChange={(event) => onChange({ clusterID: event.target.value })}
      />
      <label>
        {t("目标节点", "Destination node")}
        <span className="station-search">
          <Search size={15} aria-hidden="true" />
          <input
            type="search"
            value={query}
            placeholder={t("搜索节点或集群", "Search nodes or clusters")}
            onChange={(event) => onChange({ query: event.target.value })}
          />
        </span>
      </label>
    </div>
  );
}

function DestinationPager({
  currentPage,
  lastPage,
  zh,
  onPage,
}: {
  currentPage: number;
  lastPage: number;
  zh: boolean;
  onPage: (page: number) => void;
}) {
  const t = bilingual(zh);
  return (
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
        <DestinationPager currentPage={currentPage} lastPage={lastPage} zh={zh} onPage={onPage} />
      )}
    </section>
  );
}

// The source node and the filters, and the routes they leave. A choice that the data or another filter no longer
// holds falls back to the first that fits.
function useRouteFilters(data: OverviewData, labels: ClusterLabels, entry: StationNodeSelection) {
  const [choice, setChoice] = useState<RouteChoice>({
    site: entry.site ?? "",
    sourceID: entry.source ?? "",
    clusterID: "",
    query: "",
  });

  const sourceSites = [...new Set(data.scoped.map(({ site }) => site))];
  const activeSite = sourceSites.includes(choice.site) ? choice.site : "";
  const inSite = (member: StationMember) => !activeSite || member.site === activeSite;
  const sourceOptions = data.scoped.filter(inSite);
  const source =
    sourceOptions.find((member) => member.id === choice.sourceID) ??
    data.sources.find(inSite) ??
    sourceOptions[0];

  const routes = useMemo(() => (source ? stationNodeRoutes(data, source) : []), [data, source]);
  const clusters = [...new Set(routes.map(({ target }) => target.cluster))];
  const activeCluster = clusters.includes(choice.clusterID) ? choice.clusterID : "";
  const search = choice.query.trim().toLowerCase();
  const matching = routes.filter(
    ({ target }) =>
      (!activeCluster || target.cluster === activeCluster) &&
      `${target.id} ${labels.cluster(target.cluster)}`.toLowerCase().includes(search),
  );
  return {
    sourceSites,
    activeSite,
    sourceOptions,
    source,
    clusters,
    activeCluster,
    query: choice.query,
    matching,
    change: (change: Partial<RouteChoice>) => setChoice((current) => ({ ...current, ...change })),
  };
}

// The destination chosen among the matching routes, or the first with something to show, and the page it is on.
function useDestinations(matching: StationNodeRoute[], entry: StationNodeSelection) {
  const [targetID, setTargetID] = useState(entry.target ?? "");
  const [reversed, setReversed] = useState(entry.reverse ?? false);
  const [page, setPage] = useState<number>();
  const selected =
    matching.find(({ target }) => target.id === targetID) ??
    matching.find(({ probe, kind }) => probe || kind === "relay" || kind === "direct") ??
    matching[0];

  // A map drill-down may select a pair beyond the first page of the peer list.
  const selectedPage = selected ? Math.floor(matching.indexOf(selected) / pageSize) : 0;
  const lastPage = Math.max(0, Math.ceil(matching.length / pageSize) - 1);
  const currentPage = Math.min(page ?? selectedPage, lastPage);

  const pick = (id: string) => {
    setTargetID(id);
    setReversed(false);
  };
  return {
    selected,
    visible: matching.slice(currentPage * pageSize, (currentPage + 1) * pageSize),
    currentPage,
    lastPage,
    setPage,
    pick,
    reset: () => {
      pick("");
      setPage(0);
    },
    reversed,
    toggleReverse: () => setReversed(!reversed),
  };
}

// The chosen pair in the direction shown.
function useDirection(
  data: OverviewData,
  source: StationMember | undefined,
  selected: StationNodeRoute | undefined,
  reversed: boolean,
) {
  const direction = useMemo(() => {
    if (!reversed || !selected || !source) return selected;
    return stationNodeRoutes(data, selected.target).find(({ target }) => target.id === source.id);
  }, [data, reversed, selected, source]);
  return { directionSource: reversed ? selected?.target : source, direction };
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
  const filters = useRouteFilters(data, labels, entry);
  const destinations = useDestinations(filters.matching, entry);
  const { selected, reversed } = destinations;
  const { directionSource, direction } = useDirection(data, filters.source, selected, reversed);
  const changeFilters = (change: Partial<RouteChoice>) => {
    filters.change(change);
    destinations.reset();
  };
  return (
    <div className="station-overview">
      <RouteFiltersBar filters={filters} labels={labels} zh={zh} onChange={changeFilters} />
      <div className="station-node-workspace">
        <DestinationList
          visible={destinations.visible}
          selected={selected}
          labels={labels}
          loading={loading}
          currentPage={destinations.currentPage}
          lastPage={destinations.lastPage}
          zh={zh}
          onPick={destinations.pick}
          onPage={destinations.setPage}
        />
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
            onToggleReverse={destinations.toggleReverse}
          />
        )}
      </div>
    </div>
  );
}

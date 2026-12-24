import { useMemo, useState } from "react";
import { WALL_PAGE_SIZE } from "../lib/cameraWallLayout";
import { pageOf } from "../lib/paging";
import { stationPhase } from "../lib/stationDisplay";
import { extractStationMeta, groupOf, type FleetStation, type StationFleetMeta } from "../lib/stationFleet";
import {
  filterAndSortFleetItems,
  matchesSummaryFilter,
  type FleetPowerFilter,
  type FleetSortKey,
  type FleetViewMode,
  type SummaryFilter,
} from "../lib/stationFleetFilters";
import { groupFleet } from "../lib/stationFleetView";
import { keyOf } from "../lib/stationKeys";
import { computeFleetSummary } from "../lib/stationSummary";
import { asFleet, type GuestStation, type RobotStation } from "./guestStation";

export interface GuestFilters {
  search: string;
  clusterID: string;
  phase: string;
  summaryFilter: SummaryFilter;
  alertOnly: boolean;
  powerFilter: FleetPowerFilter;
  sort: FleetSortKey;
}

const noFilters: GuestFilters = {
  search: "",
  clusterID: "",
  phase: "",
  summaryFilter: "",
  alertOnly: false,
  powerFilter: "all",
  sort: "name",
};

function memberClusters(stations: RobotStation[]) {
  const namespaces = new Map(stations.map(({ spec, metadata }) => [spec.clusterID, metadata.namespace]));
  return [...namespaces].map(([id, agentNamespace]) => ({ id, name: id, agentNamespace }));
}

type MetaOf = (station: FleetStation) => StationFleetMeta;

function fleetKpis(fleet: GuestStation[], metaOf: MetaOf): { id: SummaryFilter; label: string; count: number }[] {
  const metrics = computeFleetSummary(fleet, metaOf);
  const metas = fleet.map(metaOf);
  const count = (matches: (meta: StationFleetMeta) => boolean) => metas.filter(matches).length;
  return [
    { id: "", label: "机器人总数", count: metrics.robots },
    { id: "allClear", label: "完全正常", count: count((meta) => meta.allClear) },
    { id: "alerts", label: "需关注异常", count: metrics.alerts },
    { id: "driver", label: "驱动就绪", count: metrics.driverReady },
    { id: "powered", label: "未启动驱动", count: count((meta) => meta.powerBucket === "powered") },
    { id: "off", label: "未上电", count: count((meta) => meta.powerBucket === "off") },
    { id: "offline", label: "离线", count: metrics.byPhase.Offline },
  ];
}

function visibleStations(fleet: GuestStation[], metaOf: MetaOf, filters: GuestFilters) {
  return filterAndSortFleetItems(fleet, metaOf, {
    q: filters.search,
    cluster: filters.clusterID,
    power: filters.powerFilter,
    alertOnly: filters.alertOnly,
    sort: filters.sort,
  }).filter((item) => {
    const phase = stationPhase(item);
    return (!filters.phase || phase === filters.phase) && matchesSummaryFilter(metaOf(item), phase, filters.summaryFilter);
  });
}

// The visible robots by cluster. A group counts all of its robots but holds only the cards of the current page, and a
// folded one takes no room on the pages.
function useCardGroups(visible: GuestStation[], metaByKey: Map<string, StationFleetMeta>, sort: FleetSortKey) {
  const [collapsed, setCollapsed] = useState(new Set<string>());
  const [pageSize, setPageSize] = useState(12);
  const [wantedPage, setPage] = useState(1);
  const { groupedItems, groups } = groupFleet(visible, metaByKey, new Set(), sort);
  const { items, page, pages } = pageOf(groupedItems.filter((item) => !collapsed.has(groupOf(item))), pageSize, wantedPage);
  const onPage = new Set(items.map(keyOf));

  const toggleGroup = (id: string) => {
    setCollapsed((current) => (current.has(id) ? new Set([...current].filter((other) => other !== id)) : new Set([...current, id])));
    setPage(1);
  };
  const setSize = (size: number) => {
    setPageSize(size);
    setPage(1);
  };
  return {
    cards: { page, pages, size: pageSize, setSize, setPage },
    toggleGroup,
    groups: [...groups.values()]
      .map(({ id, online, alerts, items: members }) => ({
        id, online, alerts,
        total: members.length,
        collapsed: collapsed.has(id),
        cards: visible.filter((item) => groupOf(item) === id && onPage.has(keyOf(item))),
      }))
      .filter((group) => group.collapsed || group.cards.length > 0),
  };
}

// The station list as the page shows it: filtered, sorted and cut into pages; a new filter starts from the first page.
export function useGuestFleet(stations: RobotStation[]) {
  const [filters, setFilters] = useState(noFilters);
  const [view, setView] = useState<FleetViewMode>("cards");
  const [wallPage, setWallPage] = useState(1);

  const known = useMemo(() => {
    const fleet = stations.map(asFleet);
    const metaByKey = new Map(fleet.map((item) => [keyOf(item), extractStationMeta(item)]));
    const metaOf = (item: FleetStation) => metaByKey.get(keyOf(item))!;
    return { fleet, metaByKey, metaOf, clusters: memberClusters(stations), kpis: fleetKpis(fleet, metaOf) };
  }, [stations]);
  const visible = useMemo(() => visibleStations(known.fleet, known.metaOf, filters), [known, filters]);
  const cardGroups = useCardGroups(visible, known.metaByKey, filters.sort);

  const filter = (patch: Partial<GuestFilters>) => {
    setFilters((current) => ({ ...current, ...patch }));
    cardGroups.cards.setPage(1);
    setWallPage(1);
  };
  return {
    ...known, ...cardGroups, visible, filters, filter, view, setView,
    wall: { ...pageOf(visible, WALL_PAGE_SIZE, wallPage), setPage: setWallPage },
  };
}

export type GuestFleet = ReturnType<typeof useGuestFleet>;

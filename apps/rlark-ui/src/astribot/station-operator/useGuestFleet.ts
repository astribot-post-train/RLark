import { useMemo, useState } from "react";
import { stationKey, stationPhase } from "../lib/stationDisplay";
import {
  extractStationMeta,
  filterAndSortFleetItems,
  matchesSummaryFilter,
  type FleetPowerFilter,
  type FleetSortKey,
  type FleetStation,
  type FleetViewMode,
  type StationFleetMeta,
  type SummaryFilter,
} from "../lib/stationFleet";
import { computeFleetSummary } from "../lib/stationSummary";
import { WALL_PAGE_SIZE } from "../pages/CameraWallView";
import { asFleet, type GuestStation, type RobotStation } from "./client";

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

// The page asked for, or the last one when the list has become shorter.
function pageOf<T>(items: T[], wanted: number, size: number) {
  const count = Math.max(1, Math.ceil(items.length / size));
  const page = Math.min(wanted, count);
  return { page, count, items: items.slice((page - 1) * size, page * size) };
}

function groupByCluster(items: GuestStation[]): Map<string, GuestStation[]> {
  const groups = new Map<string, GuestStation[]>();
  for (const item of items) {
    const { clusterID } = item.spec;
    groups.set(clusterID, [...(groups.get(clusterID) ?? []), item]);
  }
  return groups;
}

// The station list as the page shows it: filtered, sorted and cut into pages; a new filter starts from the first page.
export function useGuestFleet(stations: RobotStation[]) {
  const [filters, setFilters] = useState(noFilters);
  const [view, setView] = useState<FleetViewMode>("cards");
  const [cardPageSize, setCardPageSize] = useState(12);
  const [cardPage, setCardPage] = useState(1);
  const [wallPage, setWallPage] = useState(1);

  const known = useMemo(() => {
    const fleet = stations.map(asFleet);
    const metaByKey = new Map(fleet.map((item) => [stationKey(item), extractStationMeta(item)]));
    const metaOf = (item: FleetStation) => metaByKey.get(stationKey(item))!;
    return { fleet, metaByKey, metaOf, clusters: memberClusters(stations), kpis: fleetKpis(fleet, metaOf) };
  }, [stations]);
  const visible = useMemo(() => visibleStations(known.fleet, known.metaOf, filters), [known, filters]);
  const cards = pageOf(visible, cardPage, cardPageSize);

  const filter = (patch: Partial<GuestFilters>) => {
    setFilters((current) => ({ ...current, ...patch }));
    setCardPage(1);
    setWallPage(1);
  };
  const resizeCardPage = (size: number) => {
    setCardPageSize(size);
    setCardPage(1);
  };
  return {
    ...known, visible, filters, filter, view, setView,
    groups: groupByCluster(cards.items),
    cards: { ...cards, size: cardPageSize, setSize: resizeCardPage, setPage: setCardPage },
    wall: { ...pageOf(visible, wallPage, WALL_PAGE_SIZE), setPage: setWallPage },
  };
}

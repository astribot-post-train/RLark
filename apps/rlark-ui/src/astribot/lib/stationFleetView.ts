import type { ClusterSummary, CRDNode } from "../../types";
import type { StationItem } from "../api";
import { WALL_PAGE_SIZE } from "./cameraWallLayout.js";
import { nodeLabel } from "./displayName.js";
import { controlledRobot, isRobotNode, type ControlledRobot } from "./robotPower.js";
import { stationPhase } from "./stationDisplay.js";
import {
  filterAndSortFleetItems,
  matchesSummaryFilter,
  type FleetOccupancyFilter,
  type FleetPowerFilter,
  type FleetSortKey,
  type FleetStation,
  type StationFleetMeta,
  type SummaryFilter,
} from "./stationFleet.js";
import { keyOf, selectionKey } from "./stationKeys.js";

export interface StationFilterValues {
  clusterID: string;
  phase: string;
  search: string;
  summaryFilter: SummaryFilter;
  alertOnly: boolean;
  model: string;
  zone: string;
  powerFilter: FleetPowerFilter;
  occupancy: FleetOccupancyFilter;
  sort: FleetSortKey;
}

// Which groups are folded, the page of the cards and what the camera wall shows.
export interface FleetLayout {
  collapsed: Set<string>;
  cardPage: number;
  cardPageSize: number;
  wallKeys: Set<string>;
  wallPage: number;
}

export interface FleetGroup {
  id: string;
  name: string;
  items: FleetStation[];
  online: number;
  alerts: number;
}

export const isRetired = (item: StationItem) => stationPhase(item) === "Retired";
export const groupOf = (item: FleetStation) => item.clusterID ?? item.metadata.namespace;

export const robotOf = (item: FleetStation): ControlledRobot => ({
  key: keyOf(item),
  node: item.metadata.name,
  namespace: item.metadata.namespace,
  labels: item.labels,
  powerNote: item.annotations?.["rlark.io/power"],
});

function matchesSearch(
  item: FleetStation,
  query: string,
  node: CRDNode | undefined,
  meta: StationFleetMeta,
) {
  return [
    item.metadata.name,
    item.metadata.namespace,
    item.clusterName,
    item.spec.nodeUID,
    item.status?.observation?.systemUUID,
    node && nodeLabel(node),
    meta.model,
    meta.zone,
  ].some((value) => value?.toLocaleLowerCase().includes(query));
}

export function filterFleet({
  fleet,
  nodesByKey,
  metaByKey,
  robotPlaces,
  filters,
}: {
  fleet: FleetStation[];
  nodesByKey: Record<string, CRDNode>;
  metaByKey: Map<string, StationFleetMeta>;
  robotPlaces: Set<string>;
  filters: StationFilterValues;
}) {
  const { clusterID, model, zone, powerFilter, occupancy, alertOnly, sort } = filters;
  const query = filters.search.trim().toLocaleLowerCase();
  const candidates = fleet.filter((item) => {
    const key = keyOf(item);
    return !query || matchesSearch(item, query, nodesByKey[key], metaByKey.get(key)!);
  });
  return filterAndSortFleetItems(
    candidates,
    (item) => metaByKey.get(keyOf(item))!,
    { cluster: clusterID, model, zone, power: powerFilter, occupancy, alertOnly, sort },
  ).filter((item) => {
    const key = keyOf(item);
    const phase = stationPhase(item);
    return (
      (!filters.phase || phase === filters.phase) &&
      matchesSummaryFilter(metaByKey.get(key)!, phase, filters.summaryFilter, robotPlaces.has(key))
    );
  });
}

// The clusters with robots first, each part by name.
export const orderClusters = (clusters: ClusterSummary[], robotClusterIDs: Set<string>) =>
  [...clusters].sort(
    (a, b) =>
      Number(robotClusterIDs.has(b.id)) - Number(robotClusterIDs.has(a.id)) ||
      a.name.localeCompare(b.name),
  );

// By cluster, the clusters with robots first.
export function groupFleet(
  visible: FleetStation[],
  metaByKey: Map<string, StationFleetMeta>,
  robotClusterIDs: Set<string>,
  sort: FleetSortKey,
) {
  const groupedItems = [...visible].sort(
    (a, b) =>
      Number(robotClusterIDs.has(groupOf(b))) - Number(robotClusterIDs.has(groupOf(a))) ||
      (sort === "name" ? groupOf(a).localeCompare(groupOf(b)) : 0),
  );
  const groups = new Map<string, FleetGroup>();
  for (const item of groupedItems) {
    const id = groupOf(item);
    const group = groups.get(id) ?? {
      id,
      name: item.clusterName ?? item.metadata.namespace,
      items: [],
      online: 0,
      alerts: 0,
    };
    group.items.push(item);
    if (stationPhase(item) === "Bound") group.online++;
    if (metaByKey.get(keyOf(item))!.alertSeverity) group.alerts++;
    groups.set(id, group);
  }
  return { groupedItems, groups };
}

// Every robot of the Nodes and the list, whatever the filters show: the page's stop reaches them all.
export function heldRobotsOf(
  { items, nodesByKey }: { items: StationItem[]; nodesByKey: Record<string, CRDNode> },
  fleet: FleetStation[],
  publicInventory: boolean,
) {
  const retired = new Set(items.filter(isRetired).map(keyOf));
  const robots = [
    ...Object.values(nodesByKey).map(controlledRobot),
    ...fleet.filter((item) => publicInventory || nodesByKey[keyOf(item)]).map(robotOf),
  ];
  const byKey = new Map(robots.map((robot) => [robot.key, robot]));
  return [...byKey.values()].filter(
    (robot) => isRobotNode(robot.labels) && !retired.has(robot.key),
  );
}

// The page asked for, or the last one when the list has become shorter.
export function pageOf<T>(items: T[], pageSize: number, wantedPage: number) {
  const pages = Math.max(1, Math.ceil(items.length / pageSize));
  const page = Math.min(wantedPage, pages);
  return { pages, page, items: items.slice((page - 1) * pageSize, page * pageSize) };
}

// The cards on their page and the robots of the camera wall: those put on it, or else every one the filters show.
export function pageFleet({
  fleet,
  groupedItems,
  visibleRobots,
  isRobotItem,
  isRobotPlace,
  layout,
}: {
  fleet: FleetStation[];
  groupedItems: FleetStation[];
  visibleRobots: FleetStation[];
  isRobotItem: (item: StationItem) => boolean;
  isRobotPlace: (item: StationItem) => boolean;
  layout: FleetLayout;
}) {
  const unfolded = groupedItems.filter((item) => !layout.collapsed.has(groupOf(item)));
  const cards = pageOf(unfolded, layout.cardPageSize, layout.cardPage);
  const wallItems = layout.wallKeys.size
    ? fleet.filter((item) => isRobotItem(item) && layout.wallKeys.has(selectionKey(item)))
    : visibleRobots;
  const wall = pageOf(wallItems, WALL_PAGE_SIZE, layout.wallPage);
  return {
    unfolded,
    cardPages: cards.pages,
    currentCardPage: cards.page,
    cardKeys: new Set(cards.items.map(keyOf)),
    cardRobots: cards.items.filter(isRobotPlace).length,
    wallItems,
    wallPages: wall.pages,
    currentWallPage: wall.page,
  };
}

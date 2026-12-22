import { useMemo, useRef } from "react";
import type { ClusterSummary, CRDNode } from "../../types";
import type { StationItem, StationSummary } from "../api";
import { nodeLabel } from "../lib/displayName";
import type { Machine } from "../lib/machine";
import { readNodeRestart } from "../lib/nodeRestart";
import { controlledRobot, isRobotNode } from "../lib/robotPower.js";
import type { NodeAdmission, SiteNode } from "../lib/siteNodeDisplay";
import { clusterForStation, stationPhase } from "../lib/stationDisplay";
import {
  extractStationMeta,
  filterAndSortFleetItems,
  matchesSummaryFilter,
  type FleetOccupancyFilter,
  type FleetPowerFilter,
  type FleetSortKey,
  type FleetStation,
} from "../lib/stationFleet";
import { computeFleetSummary, selectFleetSummary } from "../lib/stationSummary";
import { WALL_PAGE_SIZE } from "./CameraWallView";
import type { FleetGroup } from "./StationListParts";
import type { SummaryFilter } from "./StationsSharedView";
import { keyOf, selectionKey } from "./useStationsData";

export function useStationFleet({
  items,
  clusters,
  nodesByKey,
  siteNodes,
  admissionsByKey,
  holderMachines,
  serverSummary,
  publicInventory,
  clusterID,
  phase,
  search,
  summaryFilter,
  alertOnly,
  model,
  zone,
  powerFilter,
  occupancy,
  sort,
  collapsed,
  cardPage,
  cardPageSize,
  wallKeys,
  wallPage,
  chosen,
}: {
  items: StationItem[];
  clusters: ClusterSummary[];
  nodesByKey: Record<string, CRDNode>;
  siteNodes: Record<string, SiteNode>;
  admissionsByKey: Map<string, NodeAdmission>;
  holderMachines: Record<string, Machine>;
  serverSummary?: StationSummary;
  publicInventory: boolean;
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
  collapsed: Set<string>;
  cardPage: number;
  cardPageSize: number;
  wallKeys: Set<string>;
  wallPage: number;
  chosen: Set<string>;
}) {
  const robotPlaces = useRef(new Map<string, StationItem>());
  const places = useMemo(() => {
    const present = new Set(items.map(keyOf));
    const away = [...robotPlaces.current].filter(
      ([key, item]) =>
        !present.has(key) &&
        holderMachines[item.metadata.name] &&
        (!clusterID || clusterForStation(clusters, item.metadata.namespace)?.id === clusterID),
    );
    return [
      ...items,
      ...away.map(
        ([, item]): StationItem => ({
          ...item,
          status: { ...item.status, node: { ...item.status?.node, state: "Offline" } },
        }),
      ),
    ];
  }, [items, holderMachines, clusterID, clusters]);

  const fleet = useMemo(
    () =>
      places.map((item): FleetStation => {
        const cluster = clusterForStation(clusters, item.metadata.namespace);
        const site = siteNodes[`${cluster?.id}/${item.metadata.name}`];
        const admission = admissionsByKey.get(`${cluster?.id}/${item.metadata.name}`);
        const node = nodesByKey[keyOf(item)];
        return {
          ...item,
          clusterName: cluster?.name,
          clusterID: cluster?.id,
          labels: {
            ...(publicInventory ? item.metadata.labels : undefined),
            ...admission?.labels,
            ...site?.labels,
            ...node?.status?.observedNodeLabels,
            ...node?.metadata.labels,
          },
          annotations: publicInventory ? item.metadata.annotations : node?.metadata.annotations,
          site,
        };
      }),
    [places, clusters, siteNodes, admissionsByKey, nodesByKey, publicInventory],
  );
  for (const item of fleet) {
    if (item.labels?.["rlark.io/robot-model"]) robotPlaces.current.set(keyOf(item), item);
  }

  const fleetByKey = useMemo(() => new Map(fleet.map((item) => [keyOf(item), item])), [fleet]);
  const metaByKey = useMemo(
    () => new Map(fleet.map((item) => [keyOf(item), extractStationMeta(item)])),
    [fleet],
  );
  const labelsOf = (item: StationItem) => fleetByKey.get(keyOf(item))?.labels;
  const isRobotItem = (item: StationItem) =>
    isRobotNode(labelsOf(item)) && stationPhase(item) !== "Retired";
  const isRobotPlace = (item: StationItem) =>
    (robotPlaces.current.has(keyOf(item)) || Boolean(holderMachines[item.metadata.name])) &&
    stationPhase(item) !== "Retired";
  const restartObservationOf = (item: StationItem) => {
    const node = nodesByKey[keyOf(item)];
    return readNodeRestart(node?.metadata?.labels, node?.metadata?.annotations);
  };
  const powerNoteOf = (key: string) =>
    nodesByKey[key]?.metadata.annotations?.["rlark.io/power"] ??
    fleetByKey.get(key)?.annotations?.["rlark.io/power"];

  const localSummary = useMemo(
    () => computeFleetSummary(fleet, (item) => metaByKey.get(keyOf(item))!),
    [fleet, metaByKey],
  );
  const metrics = selectFleetSummary(serverSummary, localSummary);
  const robotCount = metrics.robots;

  const visible = useMemo(() => {
    const query = search.trim().toLocaleLowerCase();
    const candidates = !query
      ? fleet
      : fleet.filter((item) => {
          const node = nodesByKey[keyOf(item)];
          const meta = metaByKey.get(keyOf(item))!;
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
        });
    return filterAndSortFleetItems(
      candidates,
      (item) => metaByKey.get(keyOf(item))!,
      { cluster: clusterID, model, zone, power: powerFilter, occupancy, alertOnly, sort },
    ).filter((item) => {
      const itemPhase = stationPhase(item);
      if (phase && itemPhase !== phase) return false;
      return matchesSummaryFilter(
        metaByKey.get(keyOf(item))!,
        itemPhase,
        summaryFilter,
        isRobotPlace(item),
      );
    });
  }, [
    fleet,
    nodesByKey,
    metaByKey,
    search,
    phase,
    clusterID,
    model,
    zone,
    powerFilter,
    occupancy,
    alertOnly,
    sort,
    summaryFilter,
  ]);

  const models = [...new Set([...metaByKey.values()].map((meta) => meta.model).filter(Boolean))].sort();
  const zones = [...new Set([...metaByKey.values()].map((meta) => meta.zone).filter(Boolean))].sort();
  const groupOf = (item: FleetStation) => item.clusterID ?? item.metadata.namespace;
  const robotClusterIDs = useMemo(() => new Set(fleet.filter(isRobotPlace).map(groupOf)), [fleet]);
  const orderedClusters = useMemo(
    () =>
      [...clusters].sort(
        (a, b) =>
          Number(robotClusterIDs.has(b.id)) - Number(robotClusterIDs.has(a.id)) ||
          a.name.localeCompare(b.name),
      ),
    [clusters, robotClusterIDs],
  );

  const groups = new Map<string, FleetGroup>();
  const groupedItems = [...visible].sort(
    (a, b) =>
      Number(robotClusterIDs.has(groupOf(b))) - Number(robotClusterIDs.has(groupOf(a))) ||
      (sort === "name" ? groupOf(a).localeCompare(groupOf(b)) : 0),
  );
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

  const unfolded = groupedItems.filter((item) => !collapsed.has(groupOf(item)));
  const cardPages = Math.max(1, Math.ceil(unfolded.length / cardPageSize));
  const currentCardPage = Math.min(cardPage, cardPages);
  const cardKeys = new Set(
    unfolded.slice((currentCardPage - 1) * cardPageSize, currentCardPage * cardPageSize).map(keyOf),
  );
  const visibleRobots = visible.filter(isRobotItem);
  const wallItems = wallKeys.size
    ? fleet.filter((item) => isRobotItem(item) && wallKeys.has(selectionKey(item)))
    : visibleRobots;
  const wallPages = Math.max(1, Math.ceil(wallItems.length / WALL_PAGE_SIZE));
  const currentWallPage = Math.min(wallPage, wallPages);

  const isHolderItem = (item: StationItem) =>
    Boolean(labelsOf(item)?.["rlark.io/robot-holder"]) && stationPhase(item) !== "Retired";
  const holderItems = visible.filter(isHolderItem);
  const chosenItems = visibleRobots.filter((item) => chosen.has(selectionKey(item)));
  const robotOf = (item: FleetStation) => ({
    key: keyOf(item),
    node: item.metadata.name,
    namespace: item.metadata.namespace,
    labels: item.labels,
    powerNote: item.annotations?.["rlark.io/power"],
  });
  const entries = visibleRobots.map(robotOf);
  const retired = new Set(items.filter((item) => stationPhase(item) === "Retired").map(keyOf));
  const heldRobots = [
    ...new Map(
      [
        ...Object.values(nodesByKey).map(controlledRobot),
        ...fleet.filter((item) => publicInventory || nodesByKey[keyOf(item)]).map(robotOf),
      ].map((robot) => [robot.key, robot]),
    ).values(),
  ].filter((robot) => isRobotNode(robot.labels) && !retired.has(robot.key));
  const chosenEntries = chosenItems.map(robotOf);

  return {
    places,
    fleetByKey,
    metaByKey,
    labelsOf,
    isRobotItem,
    isRobotPlace,
    isHolderItem,
    restartObservationOf,
    powerNoteOf,
    metrics,
    robotCount,
    visible,
    models,
    zones,
    orderedClusters,
    groups,
    unfolded,
    cardPages,
    currentCardPage,
    cardKeys,
    visibleRobots,
    wallItems,
    wallPages,
    currentWallPage,
    holderItems,
    chosenItems,
    entries,
    heldRobots,
    chosenEntries,
  };
}

import { useEffect, useMemo, useRef } from "react";
import type { CRDNode } from "../../types";
import type { StationItem } from "../api";
import type { Machine } from "../lib/machine";
import { robotOf } from "../lib/controlledRobot";
import { readNodeRestart } from "../lib/nodeRestart";
import { isRobotNode } from "../lib/robotPower.js";
import type { NodeAdmission } from "../lib/siteNodeDisplay";
import { cameraReportOf } from "../lib/stationCameras";
import { clusterForStation } from "../lib/stationDisplay";
import {
  extractStationMeta,
  groupOf,
  type FleetStation,
} from "../lib/stationFleet";
import {
  filterFleet,
  groupFleet,
  heldRobotsOf,
  isRetired,
  pageFleet,
  type FleetLayout,
  type StationFilterValues,
} from "../lib/stationFleetView";
import { keyOf, selectionKey } from "../lib/stationKeys";
import { computeFleetSummary, selectFleetSummary } from "../lib/stationSummary";
import { WALL_PAGE_SIZE } from "../lib/cameraWallLayout";
import type { useStationsData } from "./useStationsData";

type StationsData = Pick<
  ReturnType<typeof useStationsData>,
  "items" | "clusters" | "nodesByKey" | "siteNodes" | "serverSummary"
>;

const asOffline = (item: StationItem): StationItem => ({
  ...item,
  status: { ...item.status, node: { ...item.status?.node, state: "Offline" } },
});

// The site nodes with what their cluster, Node, site view and admission say of them. A robot whose record is gone
// while its machine is still known (it changes hands) keeps its place, shown offline.
function useFleetItems({
  data: { items, clusters, nodesByKey, siteNodes },
  admissionsByKey,
  holderMachines,
  publicInventory,
  clusterID,
}: {
  data: StationsData;
  admissionsByKey: Map<string, NodeAdmission>;
  holderMachines: Record<string, Machine>;
  publicInventory: boolean;
  clusterID: string;
}) {
  const seenRobots = useRef(new Map<string, StationItem>());
  const places = useMemo(() => {
    const present = new Set(items.map(keyOf));
    const away = [...seenRobots.current].flatMap(([key, item]) => {
      const inScope =
        !clusterID || clusterForStation(clusters, item.metadata.namespace)?.id === clusterID;
      const known = Boolean(holderMachines[item.metadata.name]);
      return !present.has(key) && known && inScope ? [asOffline(item)] : [];
    });
    return [...items, ...away];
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

  const robotPlaces = useMemo(() => {
    const isRobotPlace = (item: FleetStation) =>
      Boolean(item.labels?.["rlark.io/robot-model"]) ||
      seenRobots.current.has(keyOf(item)) ||
      Boolean(holderMachines[item.metadata.name]);
    return new Set(fleet.filter((item) => isRobotPlace(item) && !isRetired(item)).map(keyOf));
  }, [fleet, holderMachines]);
  useEffect(() => {
    for (const item of fleet) {
      if (item.labels?.["rlark.io/robot-model"]) seenRobots.current.set(keyOf(item), item);
    }
  }, [fleet]);

  return { places, fleet, robotPlaces };
}

// What the page asks of one station, by its key.
function useFleetLookups(
  fleet: FleetStation[],
  robotPlaces: Set<string>,
  nodesByKey: Record<string, CRDNode>,
) {
  const fleetByKey = useMemo(() => new Map(fleet.map((item) => [keyOf(item), item])), [fleet]);
  const metaByKey = useMemo(
    () => new Map(fleet.map((item) => [keyOf(item), extractStationMeta(item)])),
    [fleet],
  );
  const labelsOf = (item: StationItem) => fleetByKey.get(keyOf(item))?.labels;
  return {
    fleetByKey,
    metaByKey,
    labelsOf,
    cameraReportOf: (item: StationItem) => {
      const place = fleetByKey.get(keyOf(item));
      return place && cameraReportOf(place);
    },
    isRobotItem: (item: StationItem) => isRobotNode(labelsOf(item)) && !isRetired(item),
    isRobotPlace: (item: StationItem) => robotPlaces.has(keyOf(item)),
    isHolderItem: (item: StationItem) =>
      Boolean(labelsOf(item)?.["rlark.io/robot-holder"]) && !isRetired(item),
    restartObservationOf: (item: StationItem) => {
      const node = nodesByKey[keyOf(item)];
      return readNodeRestart(node?.metadata?.labels, node?.metadata?.annotations);
    },
    powerNoteOf: (key: string) =>
      nodesByKey[key]?.metadata.annotations?.["rlark.io/power"] ??
      fleetByKey.get(key)?.annotations?.["rlark.io/power"],
  };
}

const distinct = (values: string[]) => [...new Set(values.filter(Boolean))].sort();

export function useStationFleet({
  data,
  admissionsByKey,
  holderMachines,
  publicInventory,
  filters,
  layout,
  chosen,
}: {
  data: StationsData;
  admissionsByKey: Map<string, NodeAdmission>;
  holderMachines: Record<string, Machine>;
  publicInventory: boolean;
  filters: StationFilterValues;
  layout: FleetLayout;
  chosen: Set<string>;
}) {
  const { clusters, nodesByKey } = data;
  const { places, fleet, robotPlaces } = useFleetItems({
    data,
    admissionsByKey,
    holderMachines,
    publicInventory,
    clusterID: filters.clusterID,
  });
  const lookups = useFleetLookups(fleet, robotPlaces, nodesByKey);
  const { metaByKey, isRobotItem, isHolderItem } = lookups;

  const localSummary = useMemo(
    () => computeFleetSummary(fleet, (item) => metaByKey.get(keyOf(item))!),
    [fleet, metaByKey],
  );
  const metrics = selectFleetSummary(data.serverSummary, localSummary);

  const visible = useMemo(
    () => filterFleet({ fleet, nodesByKey, metaByKey, robotPlaces, filters }),
    [fleet, nodesByKey, metaByKey, robotPlaces, filters],
  );
  const robotClusterIDs = useMemo(
    () => new Set(fleet.filter((item) => robotPlaces.has(keyOf(item))).map(groupOf)),
    [fleet, robotPlaces],
  );
  const orderedClusters = useMemo(
    () =>
      [...clusters].sort(
        (a, b) =>
          Number(robotClusterIDs.has(b.id)) - Number(robotClusterIDs.has(a.id)) ||
          a.name.localeCompare(b.name),
      ),
    [clusters, robotClusterIDs],
  );
  const { groupedItems, groups } = groupFleet(visible, metaByKey, robotClusterIDs, filters.sort);

  const visibleRobots = visible.filter(isRobotItem);
  const chosenItems = visibleRobots.filter((item) => chosen.has(selectionKey(item)));
  const metas = [...metaByKey.values()];

  return {
    ...lookups,
    ...pageFleet({
      fleet,
      groupedItems,
      visibleRobots,
      isRobotItem,
      layout,
      wallPageSize: WALL_PAGE_SIZE,
    }),
    places,
    metrics,
    robotPlaces,
    robotCount: metrics.robots,
    visible,
    models: distinct(metas.map((meta) => meta.model)),
    zones: distinct(metas.map((meta) => meta.zone)),
    orderedClusters,
    groups,
    visibleRobots,
    holderItems: visible.filter(isHolderItem),
    chosenItems,
    entries: visibleRobots.map(robotOf),
    heldRobots: heldRobotsOf(data, fleet, publicInventory),
    chosenEntries: chosenItems.map(robotOf),
  };
}

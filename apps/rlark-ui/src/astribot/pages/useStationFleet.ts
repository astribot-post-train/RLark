import { useEffect, useMemo, useRef, type RefObject } from "react";
import type { CRDNode } from "../../types";
import type { StationItem } from "../api";
import type { Machine } from "../lib/machine";
import { robotOf } from "../lib/controlledRobot";
import { readNodeRestart } from "../lib/nodeRestart";
import { hasHolder } from "../lib/robotHolder";
import { isRobot, isRobotNode } from "../lib/robotPower.js";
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
  orderClusters,
  pageFleet,
  type FleetLayout,
  type StationFilterValues,
} from "../lib/stationFleetView";
import { clusterNodeKey, keyOf, selectionKey } from "../lib/stationKeys";
import { computeFleetSummary } from "../lib/stationSummary";
import type { useStationsData } from "./useStationsData";

type StationsData = Pick<
  ReturnType<typeof useStationsData>,
  "items" | "clusters" | "nodesByKey" | "siteNodes"
>;

const asOffline = (item: StationItem): StationItem => ({
  ...item,
  status: { ...item.status, node: { ...item.status?.node, state: "Offline" } },
});

// The keys of the stations that are a robot's place: it is one, was one before, or its machine is known.
function useRobotPlaces(
  fleet: FleetStation[],
  holderMachines: Record<string, Machine>,
  seenRobots: RefObject<Map<string, StationItem>>,
) {
  const robotPlaces = useMemo(() => {
    const isRobotPlace = (item: FleetStation) =>
      isRobot(item.labels) ||
      seenRobots.current.has(keyOf(item)) ||
      Boolean(holderMachines[item.metadata.name]);
    return new Set(fleet.filter((item) => isRobotPlace(item) && !isRetired(item)).map(keyOf));
  }, [fleet, holderMachines, seenRobots]);
  useEffect(() => {
    for (const item of fleet) {
      if (isRobot(item.labels)) seenRobots.current.set(keyOf(item), item);
    }
  }, [fleet, seenRobots]);
  return robotPlaces;
}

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
  // Every robot shown so far, filled after each render: the memos below find in it the robots of the renders before.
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
        const machineKey = clusterNodeKey(cluster?.id, item.metadata.name);
        const site = siteNodes[machineKey];
        const admission = admissionsByKey.get(machineKey);
        const node = nodesByKey[keyOf(item)];
        const annotations = publicInventory ? item.metadata.annotations : node?.metadata.annotations;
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
          annotations,
          site,
        };
      }),
    [places, clusters, siteNodes, admissionsByKey, nodesByKey, publicInventory],
  );

  const robotPlaces = useRobotPlaces(fleet, holderMachines, seenRobots);
  return { fleet, robotPlaces };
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
      hasHolder(labelsOf(item)) && !isRetired(item),
    restartObservationOf: (item: StationItem) => {
      const node = nodesByKey[keyOf(item)];
      return readNodeRestart(node?.metadata.labels, node?.metadata.annotations);
    },
    powerNoteOf: (key: string) => fleetByKey.get(key)?.annotations?.["rlark.io/power"],
  };
}

// The clusters that hold robots come first.
function useClusterOrder(
  clusters: StationsData["clusters"],
  fleet: FleetStation[],
  robotPlaces: Set<string>,
) {
  const robotClusterIDs = useMemo(
    () => new Set(fleet.filter((item) => robotPlaces.has(keyOf(item))).map(groupOf)),
    [fleet, robotPlaces],
  );
  const orderedClusters = useMemo(
    () => orderClusters(clusters, robotClusterIDs),
    [clusters, robotClusterIDs],
  );
  return { robotClusterIDs, orderedClusters };
}

const distinct = (values: string[]) => [...new Set(values.filter(Boolean))].sort();

type useStationFleetProps = {
  data: StationsData;
  admissionsByKey: Map<string, NodeAdmission>;
  holderMachines: Record<string, Machine>;
  publicInventory: boolean;
  filters: StationFilterValues;
  layout: FleetLayout;
  chosen: Set<string>;
};

export function useStationFleet({
  data,
  admissionsByKey,
  holderMachines,
  publicInventory,
  filters,
  layout,
  chosen,
}: useStationFleetProps) {
  const { clusters, nodesByKey } = data;
  const { fleet, robotPlaces } = useFleetItems({
    data,
    admissionsByKey,
    holderMachines,
    publicInventory,
    clusterID: filters.clusterID,
  });
  const lookups = useFleetLookups(fleet, robotPlaces, nodesByKey);
  const { metaByKey, isRobotItem, isRobotPlace, isHolderItem } = lookups;

  const metrics = useMemo(
    () => computeFleetSummary(fleet, (item) => metaByKey.get(keyOf(item))!),
    [fleet, metaByKey],
  );

  const visible = useMemo(
    () => filterFleet({ fleet, nodesByKey, metaByKey, robotPlaces, filters }),
    [fleet, nodesByKey, metaByKey, robotPlaces, filters],
  );
  const { robotClusterIDs, orderedClusters } = useClusterOrder(clusters, fleet, robotPlaces);
  const { groupedItems, groups } = groupFleet(visible, metaByKey, robotClusterIDs, filters.sort);

  const visibleRobots = visible.filter(isRobotItem);
  const chosenItems = visibleRobots.filter((item) => chosen.has(selectionKey(item)));
  const metas = [...metaByKey.values()];

  return {
    ...lookups,
    ...pageFleet({ fleet, groupedItems, visibleRobots, isRobotItem, isRobotPlace, layout }),
    metrics,
    robotPlaces,
    // Every place has a cell only where no filter hides the robot that stands there.
    layByPlace: filters.sort === "place" && visible.filter(isRobotPlace).length === fleet.filter(isRobotPlace).length,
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

export type StationFleet = ReturnType<typeof useStationFleet>;

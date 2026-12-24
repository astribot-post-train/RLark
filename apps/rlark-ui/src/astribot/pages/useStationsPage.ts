import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import type { StationItem } from "../api";
import { useRobotMachines } from "../components/useRobotMachines";
import type { CameraView } from "../lib/cameras";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import type { FleetGroup } from "../lib/stationFleetView";
import { clusterNodeKey, keyOf } from "../lib/stationKeys";
import { publicEdition } from "../lib/webBase";
import { useRobotFleetToggles } from "./useRobotFleetToggles";
import { useStationActions } from "./useStationActions";
import { useStationAdmissions } from "./useStationAdmissions";
import { useStationFleet } from "./useStationFleet";
import { useStationsData } from "./useStationsData";
import { useStationsViewState, useStationsViewSync } from "./useStationsViewState";

export type OpenJoin = (reissued?: IssuedNodeAdmission, sshJoin?: NodeJoinTarget) => void;

// What the page reads: the stations, the join codes it shows and the machines of the robots that change hands.
function useStationsReads({
  clusterID,
  overlayState,
  publicInventory,
  zh,
}: {
  clusterID: string;
  overlayState: { openKey: string; showAdmissions: boolean };
  publicInventory: boolean;
  zh: boolean;
}) {
  const data = useStationsData({ clusterID, publicInventory, zh });
  const detailClusterID = clusterForStation(data.clusters, overlayState.openKey.split("/")[0])?.id;
  const admissions = useStationAdmissions({
    clusters: data.clusters,
    clusterID,
    admissionsScope: overlayState.showAdmissions ? "*" : detailClusterID || "",
  });
  const holderMachines = useRobotMachines(!publicInventory && data.items.length > 0).machines;
  return { data, admissions, holderMachines };
}

// What the page's reads say of one station: its cluster, its join code, its cameras' last report and, of a robot that
// can change hands, its Node and machine.
const stationLookups = (
  { data: { clusters, nodesByKey }, admissions, holderMachines }: ReturnType<typeof useStationsReads>,
  { fleetByKey, labelsOf, isHolderItem }: ReturnType<typeof useStationFleet>,
) => {
  const { admissionsByKey } = admissions;
  const clusterOf = (item: StationItem) => clusterForStation(clusters, item.metadata.namespace);
  // The Node with the labels the page shows for it; it may be away while the robot changes hands.
  const holderNodeOf = (item: StationItem) => {
    const node = nodesByKey[keyOf(item)];
    const { name, namespace } = item.metadata;
    const metadata = { ...node?.metadata, name, namespace, labels: labelsOf(item) };
    return { ...node, metadata } as CRDNode;
  };
  return {
    clusterOf,
    holderNodeOf,
    holderOf: (item: StationItem) =>
      isHolderItem(item)
        ? { node: holderNodeOf(item), machine: holderMachines[item.metadata.name] }
        : undefined,
    admissionOf: (item: StationItem) =>
      admissionsByKey.get(clusterNodeKey(clusterOf(item)?.id, item.metadata.name)),
    cameraReportOf: (item: StationItem) =>
      fleetByKey.get(keyOf(item))?.annotations?.["rlark.io/cameras"],
  };
};

// What a cluster's fold-away heading shows, in the card groups and above the table.
const groupHeading = (
  group: FleetGroup,
  { collapsed, toggleGroup }: ReturnType<typeof useStationsViewState>["viewState"],
  zh: boolean,
) => ({
  name: group.name,
  online: group.online,
  total: group.items.length,
  alerts: group.alerts,
  collapsed: collapsed.has(group.id),
  onToggle: () => toggleGroup(group.id),
  zh,
});

// Everything the site-node page's sections show and do. A section takes it whole; the parts in it only their values.
export type StationsPageModel = ReturnType<typeof useStationsPage>;

export function useStationsPage(copy: Copy, onJoin: OpenJoin) {
  const zh = copy.nav.overview === "总览";
  const publicInventory = publicEdition();
  const { filters, viewState, selection, overlays: overlayState } = useStationsViewState();
  const reads = useStationsReads({ clusterID: filters.clusterID, overlayState, publicInventory, zh });
  const { data, admissions, holderMachines } = reads;
  const { items, clusters, nodesByKey, siteNodeOf, siteDataState, siteDataStateOf, load } = data;

  const fleet = useStationFleet({
    data,
    filters: filters.values,
    layout: viewState,
    admissionsByKey: admissions.admissionsByKey,
    holderMachines,
    publicInventory,
    chosen: selection.chosen,
  });
  const { heldRobots, chosenEntries, isRobotItem, labelsOf } = fleet;
  const lookups = stationLookups(reads, fleet);
  const { admissionOf, cameraReportOf } = lookups;
  const view = useStationsViewSync(viewState, {
    read: !data.loading && siteDataState !== "loading",
    robotCount: fleet.metrics.robots,
    cardRobots: fleet.cardRobots,
  });
  const toggles = useRobotFleetToggles({ heldRobots, chosenEntries, nodesByKey, zh, load });
  const rejoin = { items, siteNodeOf, siteDataState, siteDataStateOf, isRobotItem, admissionOf, now: data.now };
  const { updateNodes } = data;
  const actions = useStationActions({
    rejoin, clusters, nodesByKey, updateNodes, labelsOf, publicInventory, zh, load, onJoin,
  });

  const openZoom = (item: StationItem, cameraView: CameraView, trigger: HTMLElement) =>
    overlayState.openZoom(item, cameraView, trigger, {
      siteNode: siteNodeOf(item),
      cameraAnnotation: cameraReportOf(item),
      zh,
      camerasAvailable: publicInventory || siteDataStateOf(item) !== "unavailable",
    });

  return {
    zh, publicInventory, filters, viewState, selection, overlayState, data, admissions, holderMachines, fleet, view,
    toggles, actions, openZoom, ...lookups,
    detailItem: fleet.fleetByKey.get(overlayState.openKey),
    groupToggle: (group: FleetGroup) => groupHeading(group, viewState, zh),
  };
}

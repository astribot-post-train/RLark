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

// What the page's reads say of one station: its cluster, its join code and its cameras' last report.
const stationLookups = (
  { clusters }: ReturnType<typeof useStationsData>,
  { admissionsByKey }: ReturnType<typeof useStationAdmissions>,
  { fleetByKey }: ReturnType<typeof useStationFleet>,
) => {
  const clusterOf = (item: StationItem) => clusterForStation(clusters, item.metadata.namespace);
  return {
    clusterOf,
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

// Everything the site-node page's parts show and do; each part takes it whole and reads what it needs.
export type StationsPageModel = ReturnType<typeof useStationsPage>;

export function useStationsPage(copy: Copy, onJoin: OpenJoin) {
  const zh = copy.nav.overview === "总览";
  const publicInventory = publicEdition();
  const { filters, viewState, selection, overlays: overlayState } = useStationsViewState();
  const data = useStationsData({ clusterID: filters.clusterID, publicInventory, zh });

  const detailClusterID = clusterForStation(data.clusters, overlayState.openKey.split("/")[0])?.id;
  const admissions = useStationAdmissions({
    clusters: data.clusters,
    clusterID: filters.clusterID,
    admissionsScope: overlayState.showAdmissions ? "*" : detailClusterID || "",
  });

  const holderMachines = useRobotMachines(!publicInventory && data.items.length > 0).machines;
  const fleet = useStationFleet({
    data,
    filters: filters.values,
    layout: viewState,
    admissionsByKey: admissions.admissionsByKey,
    holderMachines,
    publicInventory,
    chosen: selection.chosen,
  });
  const lookups = stationLookups(data, admissions, fleet);
  const detailItem = fleet.fleetByKey.get(overlayState.openKey);
  const view = useStationsViewSync({
    ...data,
    ...viewState,
    ...fleet,
    robotCount: fleet.metrics.robots,
  });
  const toggles = useRobotFleetToggles({
    ...fleet,
    nodesByKey: data.nodesByKey,
    zh,
    load: data.load,
  });
  const actions = useStationActions({
    ...data,
    ...fleet,
    publicInventory,
    zh,
    onJoin,
    admissionOf: lookups.admissionOf,
  });

  const openZoom = (item: StationItem, cameraView: CameraView, trigger: HTMLElement) =>
    overlayState.openZoom(item, cameraView, trigger, {
      siteNode: data.siteNodeOf(item),
      cameraAnnotation: lookups.cameraReportOf(item),
      zh,
      camerasAvailable: publicInventory || data.siteDataStateOf(item) !== "unavailable",
    });

  return {
    zh,
    publicInventory,
    filters,
    viewState,
    selection,
    overlayState,
    data,
    admissions,
    holderMachines,
    fleet,
    view,
    toggles,
    actions,
    detailItem,
    ...lookups,
    openZoom,
    groupToggle: (group: FleetGroup) => groupHeading(group, viewState, zh),
  };
}

// The robot's Node with the labels the page shows for it; its Node may be away while the robot changes hands.
export function holderNodeOf({ data, fleet }: StationsPageModel, item: StationItem): CRDNode {
  const node = data.nodesByKey[keyOf(item)];
  return {
    ...node,
    metadata: {
      ...node?.metadata,
      name: item.metadata.name,
      namespace: item.metadata.namespace,
      labels: fleet.labelsOf(item),
    },
  } as CRDNode;
}

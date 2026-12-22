import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import type { StationItem } from "../api";
import { useRobotMachines } from "../components/useRobotMachines";
import type { CameraView } from "../lib/cameras";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import type { FleetGroup } from "../lib/stationFleetView";
import { keyOf } from "../lib/stationKeys";
import { publicEdition } from "../lib/webBase";
import { useRobotFleetToggles } from "./useRobotFleetToggles";
import { useStationActions } from "./useStationActions";
import { useStationAdmissions } from "./useStationAdmissions";
import { useStationFleet } from "./useStationFleet";
import { useStationsData } from "./useStationsData";
import { useStationsViewState, useStationsViewSync } from "./useStationsViewState";

export type OpenJoin = (reissued?: IssuedNodeAdmission, sshJoin?: NodeJoinTarget) => void;

// Everything the site-node page's parts show and do; each part takes it whole and reads what it needs.
export type StationsPageModel = ReturnType<typeof useStationsPage>;

export function useStationsPage(copy: Copy, onJoin: OpenJoin) {
  const zh = copy.nav.overview === "总览";
  const publicInventory = publicEdition();
  const { filters, viewState, selection, overlays: overlayState } = useStationsViewState();
  const data = useStationsData({ clusterID: filters.clusterID, publicInventory, zh });
  const clusterOf = (item: StationItem) =>
    clusterForStation(data.clusters, item.metadata.namespace);

  const detailItem = overlayState.openKey
    ? data.items.find((item) => keyOf(item) === overlayState.openKey)
    : undefined;
  const detailClusterID = detailItem && clusterOf(detailItem)?.id;
  const admissions = useStationAdmissions({
    clusters: data.clusters,
    clusterID: filters.clusterID,
    admissionsScope: overlayState.showAdmissions ? "*" : detailClusterID || "",
  });
  const admissionOf = (item: StationItem) =>
    admissions.admissionsByKey.get(`${clusterOf(item)?.id}/${item.metadata.name}`);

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
  const view = useStationsViewSync({ ...data, ...viewState, ...fleet });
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
    admissionOf,
  });

  const cameraReportOf = (item: StationItem) =>
    fleet.fleetByKey.get(keyOf(item))?.annotations?.["rlark.io/cameras"];
  const openZoom = (item: StationItem, cameraView: CameraView, trigger: HTMLElement) =>
    overlayState.openZoom(item, cameraView, trigger, {
      siteNode: data.siteNodeOf(item),
      cameraAnnotation: cameraReportOf(item),
      zh,
      camerasAvailable: publicInventory || data.siteDataStateOf(item) !== "unavailable",
    });

  // What a cluster's fold-away heading shows, in the card groups and above the table.
  const groupToggle = (group: FleetGroup) => ({
    name: group.name,
    online: group.online,
    total: group.items.length,
    alerts: group.alerts,
    collapsed: viewState.collapsed.has(group.id),
    onToggle: () => viewState.toggleGroup(group.id),
    zh,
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
    clusterOf,
    admissionOf,
    cameraReportOf,
    openZoom,
    groupToggle,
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

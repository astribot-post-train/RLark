import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import type { StationItem } from "../api";
import { useRobotMachines } from "../components/useRobotMachines";
import { isZh } from "../i18n";
import type { CameraView } from "../lib/cameras";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import type { FleetGroup } from "../lib/stationFleetView";
import { clusterNodeKey, keyOf, selectionKey } from "../lib/stationKeys";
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

type ViewState = ReturnType<typeof useStationsViewState>;

// What the page's reads say of one station, and what a press on it opens.
const stationView = (
  item: StationItem,
  { reads: { data, admissions, holderMachines }, fleet, selection, overlayState, publicInventory, zh }: {
    reads: ReturnType<typeof useStationsReads>;
    fleet: ReturnType<typeof useStationFleet>;
    selection: ViewState["selection"];
    overlayState: ViewState["overlays"];
    publicInventory: boolean;
    zh: boolean;
  },
) => {
  const key = keyOf(item);
  const { name, namespace } = item.metadata;
  const cluster = clusterForStation(data.clusters, namespace);
  const node = data.nodesByKey[key];
  const labels = fleet.labelsOf(item);
  const siteNode = data.siteNodeOf(item);
  const siteDataState = data.siteDataStateOf(item);
  const cameraReport = fleet.fleetByKey.get(key)?.annotations?.["rlark.io/cameras"];
  const holderMachine = holderMachines[name];
  // The Node with the labels the page shows for it; it may be away while the robot changes hands.
  const holderNode = { ...node, metadata: { ...node?.metadata, name, namespace, labels } } as CRDNode;
  return {
    item, key, cluster, labels, siteNode, siteDataState, cameraReport, holderMachine, holderNode, zh,
    now: data.now,
    node: data.nodeOf(item),
    hasNode: Boolean(node),
    // The public list has no site data to wait for: its camera report is all a card shows.
    cardDataState: publicInventory && cameraReport ? ("ready" as const) : siteDataState,
    // A robot that can change hands: what its holder's switch needs.
    holder: fleet.isHolderItem(item) ? { node: holderNode, machine: holderMachine } : undefined,
    admission: admissions.admissionsByKey.get(clusterNodeKey(cluster?.id, name)),
    powerNote: fleet.powerNoteOf(key),
    repairNote: node?.metadata.annotations?.["rlark.io/repair"],
    restartObservation: fleet.restartObservationOf(item),
    expanded: overlayState.openKey === key,
    chosen: selection.chosen.has(selectionKey(item)),
    onToggle: () => overlayState.toggleOpen(item),
    onChoose: (checked: boolean) => selection.choose(item, checked),
    onZoom: (cameraView: CameraView, trigger: HTMLElement) =>
      overlayState.openZoom(item, cameraView, trigger, {
        siteNode,
        cameraAnnotation: cameraReport,
        zh,
        camerasAvailable: publicInventory || siteDataState !== "unavailable",
      }),
  };
};

export type StationView = ReturnType<typeof stationView>;
export type StationActions = ReturnType<typeof useStationActions>;

// What a cluster's fold-away heading shows, in the card groups and above the table.
const groupHeading = (
  group: FleetGroup,
  { collapsed, toggleGroup }: ViewState["viewState"],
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
  const zh = isZh(copy);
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
  const stationOf = (item: StationItem) =>
    stationView(item, { reads, fleet, selection, overlayState, publicInventory, zh });
  const view = useStationsViewSync(viewState, {
    read: !data.loading && siteDataState !== "loading",
    robotCount: fleet.metrics.robots,
    cardRobots: fleet.cardRobots,
  });
  const toggles = useRobotFleetToggles({ heldRobots, chosenEntries, nodesByKey, zh, load });
  const rejoin = {
    items, siteNodeOf, siteDataState, siteDataStateOf, isRobotItem, now: data.now,
    admissionOf: (item: StationItem) => stationOf(item).admission,
  };
  const { updateNodes } = data;
  const actions = useStationActions({
    rejoin, clusters, nodesByKey, updateNodes, labelsOf, publicInventory, zh, load, onJoin,
  });

  const detailItem = fleet.fleetByKey.get(overlayState.openKey);
  return {
    zh, filters, viewState, selection, overlayState, data, admissions, fleet, view, toggles, actions,
    stationOf,
    detail: detailItem && stationOf(detailItem),
    groupToggle: (group: FleetGroup) => groupHeading(group, viewState, zh),
  };
}

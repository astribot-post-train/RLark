import type { Copy } from "../../i18n";
import type { StationItem } from "../api";
import { useRobotMachines } from "../components/useRobotMachines";
import { isZh } from "../i18n";
import type { NodeJoinTarget } from "../lib/nodeJoin";
import type { IssuedNodeAdmission } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import type { FleetGroup } from "../lib/stationFleetView";
import { publicEdition } from "../lib/webBase";
import { stationView } from "./stationView";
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

export type StationActions = ReturnType<typeof useStationActions>;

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

// Everything the site-node page shows and does. Only the page itself takes it whole: a section gets its part.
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
    stationView(item, { ...reads, fleet, publicInventory }, { selection, overlayState, zh });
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

import type { StationItem } from "../api";
import type { useRobotMachines } from "../components/useRobotMachines";
import type { CameraView } from "../lib/cameras";
import { clusterForStation } from "../lib/stationDisplay";
import { clusterNodeKey, keyOf, selectionKey } from "../lib/stationKeys";
import type { useStationAdmissions } from "./useStationAdmissions";
import type { StationFleet } from "./useStationFleet";
import type { useStationOverlays } from "./useStationOverlays";
import type { useStationsData } from "./useStationsData";
import type { StationSelection } from "./useStationsViewState";

// What the page read of its stations.
type StationsReads = {
  data: ReturnType<typeof useStationsData>;
  admissions: ReturnType<typeof useStationAdmissions>;
  holderMachines: ReturnType<typeof useRobotMachines>["machines"];
  fleet: StationFleet;
  publicInventory: boolean;
};

// What the page's reads say of one station.
function stationReport(
  item: StationItem,
  { data, admissions, holderMachines, fleet, publicInventory }: StationsReads,
) {
  const key = keyOf(item);
  const { name, namespace } = item.metadata;
  const cluster = clusterForStation(data.clusters, namespace);
  const node = data.nodesByKey[key];
  const labels = fleet.labelsOf(item);
  const siteDataState = data.siteDataStateOf(item);
  const cameraReport = fleet.cameraReportOf(item);
  const holderMachine = holderMachines[name];
  // The Node with the labels the page shows for it; it may be away while the robot changes hands.
  const holderNode = { ...node, metadata: { ...node?.metadata, name, namespace, labels } };
  return {
    item, key, cluster, labels, siteDataState, cameraReport, holderMachine,
    now: data.now,
    node: data.nodeOf(item),
    hasNode: Boolean(node),
    siteNode: data.siteNodeOf(item),
    // The public list has no site data to wait for: its camera report is all a card shows.
    cardDataState: publicInventory && cameraReport ? ("ready" as const) : siteDataState,
    // A robot that can change hands: what its holder's switch needs.
    holder: fleet.isHolderItem(item) ? { node: holderNode, machine: holderMachine } : undefined,
    admission: admissions.admissionsByKey.get(clusterNodeKey(cluster?.id, name)),
    powerNote: fleet.powerNoteOf(key),
    // The robot's repair pipeline (repair.py).
    repairNote: node?.metadata.annotations?.["rlark.io/repair"],
    // The camera calibration in force, a CalibrationRecord.
    calibrationNote: node?.metadata.annotations?.["rlark.io/robot-calibration"],
    restartObservation: fleet.restartObservationOf(item),
  };
}

// One station as the page shows it: its report, whether it is open or chosen, and what a press on it opens.
export function stationView(
  item: StationItem,
  reads: StationsReads,
  { selection, overlayState, zh }: {
    selection: StationSelection;
    overlayState: ReturnType<typeof useStationOverlays>;
    zh: boolean;
  },
) {
  const report = stationReport(item, reads);
  return {
    ...report,
    zh,
    expanded: overlayState.openKey === report.key,
    chosen: selection.chosen.has(selectionKey(item)),
    onToggle: () => overlayState.toggleOpen(item),
    onChoose: (checked: boolean) => selection.choose(item, checked),
    onZoom: (cameraView: CameraView, trigger: HTMLElement) =>
      overlayState.openZoom(item, cameraView, trigger, {
        cameraReport: report.cameraReport,
        zh,
        camerasAvailable: reads.publicInventory || report.siteDataState !== "unavailable",
      }),
  };
}

export type StationView = ReturnType<typeof stationView>;

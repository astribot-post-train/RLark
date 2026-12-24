import { bilingual } from "../i18n.js";
import { cameraCells, publishedCameras, type CameraCell } from "./cameras.js";
import type { FleetStation } from "./stationFleet.js";
import { stationTileState } from "./stationTile.js";

// A robot's camera report as its Node's annotation last had it, or the site-node view's where the page reads no Nodes.
export const cameraReportOf = (item: FleetStation) => item.annotations?.["rlark.io/cameras"] ?? item.site?.cameras;

export const reportedCameraCells = (item: FleetStation, zh: boolean) =>
  cameraCells(publishedCameras(cameraReportOf(item)), zh);

// A camera of a robot the plane does not see: its last report is not shown as live, and no frame is asked for.
export function offlineCell(cell: CameraCell, zh: boolean): CameraCell {
  if (cell.present === false) return cell;
  return {
    ...cell, badge: bilingual(zh)("离线", "Offline"), tone: "stopped", age: "—",
    frames: false, note: undefined, advice: undefined,
  };
}

export function stationCameraCells(item: FleetStation, zh: boolean) {
  const cells = reportedCameraCells(item, zh);
  return stationTileState(item, item.labels).offline ? cells.map((cell) => offlineCell(cell, zh)) : cells;
}

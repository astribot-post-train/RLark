import { bilingual } from "../i18n.js";
import type { StationFleetMeta } from "./stationFleet.js";
import { matchesSummaryFilter, type SummaryFilter } from "./stationFleetFilters.js";
import type { FleetSummary } from "./stationSummary.js";

export function buildStationKpis(
  metaByKey: Map<string, StationFleetMeta>,
  robotPlaces: Set<string>,
  metrics: FleetSummary,
  robotCount: number,
  zh: boolean,
): { id: SummaryFilter; label: string; count: number }[] {
  const t = bilingual(zh);
  const metas = [...metaByKey];
  const matching = (filter: SummaryFilter) =>
    metas.filter(([key, meta]) => matchesSummaryFilter(meta, "", filter, robotPlaces.has(key))).length;
  return [
    { id: "robots", label: t("机器人总数", "Robots"), count: robotCount },
    { id: "allClear", label: t("完全正常", "All clear"), count: matching("allClear") },
    { id: "alerts", label: t("需关注异常", "Needs attention"), count: metrics.alerts },
    { id: "driver", label: t("驱动就绪", "Drivers ready"), count: metrics.driverReady },
    { id: "powered", label: t("未启动驱动", "Driver stopped"), count: matching("powered") },
    { id: "off", label: t("未上电", "Off"), count: matching("off") },
    { id: "home", label: t("已回位", "Home"), count: matching("home") },
    { id: "notHome", label: t("未回位", "Not home"), count: matching("notHome") },
    { id: "calling", label: t("呼叫中", "Calling"), count: matching("calling") },
    { id: "camera", label: t("相机异常", "Camera faults"), count: metrics.cameraFault },
    { id: "occupied", label: t("占用中", "Occupied"), count: metrics.occupied },
    { id: "free", label: t("未占用", "Free"), count: matching("free") },
    { id: "offline", label: t("离线", "Offline"), count: metrics.byPhase.Offline },
    { id: "vendor", label: t("归还厂商", "With vendor"), count: matching("vendor") },
  ];
}
